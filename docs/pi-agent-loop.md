# Pi Agent Loop 原理剖析：如何从零复刻一个编码智能体的主循环

> 本文分析 [Pi](https://github.com/earendil-works/pi) 仓库中 `pi-agent-core`（不依赖任何具体框架的 Agent 运行时）与 `pi-coding-agent`（面向编码场景的完整实现）的 agent loop。
>
> 目标不是代码走读，而是**概念抽象**：抽出那些换成 Go / Rust / Python / Java 都成立的结构性决策，让你能用任意语言复刻它的精髓。
>
> 参考入口（如果你想对照源码）：
> - `packages/agent/src/agent-loop.ts`：循环本体
> - `packages/agent/src/types.ts`：所有协议与钩子的类型定义（最值得读的文件）
> - `packages/agent/README.md`：对外语义说明
> - `packages/coding-agent/src/core/agent-session.ts`：把循环接到"真实产品"上的适配层
> - `packages/coding-agent/src/core/compaction/`：上下文压缩
> - `packages/ai/src/utils/transcript.ts`：system message 的重放语义

---

## 0. 一句话概括

> **Agent loop 是一个"消息记录 → 投影成 LLM 载荷 → 拿到助手回复 → 执行工具 → 追加结果 → 判断是否继续"的确定性状态机。所有智能感来自模型，所有工程感来自这个状态机的边界设计。**

一个常见的误解是把 agent 想成"一个 while 循环里调用 LLM"。真正难的不是循环，而是循环周围的六件事：

1. **三层数据模型**：会话日志、运行时消息、LLM 载荷，彼此不能混淆；
2. **回合（turn）的边界**：一次模型调用 + 它请求的工具执行 = 一个回合；
3. **控制平面**：用户可以在智能体工作时插话（steering），也可以排队（follow-up）；
4. **预算管理**：上下文窗口会满，必须有压缩、截断、输出卸载；
5. **错误即数据**：失败不抛异常，而是变成模型能读到的消息；
6. **可观测性**：所有状态变化都以有序事件流暴露，UI 只是事件的一个投影。

下面逐个拆开。

---

## 1. 第一性原理：LLM 调用到底是什么形状

抛开所有框架，一次 LLM 调用是一个**纯函数**：

```
response = model(system_prompt, message_list, tool_declarations, options)
```

其中：

- `message_list` 是**有角色、有顺序、有结构的消息序列**（user / assistant / tool_result）；
- `tool_declarations` 是**当前允许模型调用的工具清单**（名字、描述、JSON Schema）；
- 模型不会"执行"任何东西，它只会返回**文本**和**工具调用意图**（tool call：id + name + arguments）。

因此，一个 agent 运行时能做的全部事情就是：

1. 维护一份**模型可以理解的消息序列**；
2. 在每次调用前，把它整理成合法载荷（裁剪、转换、注入提示）；
3. 把模型返回的工具调用**真正执行**，并把结果作为新消息追加；
4. 决定是否再来一次。

**关键洞察一：循环本身没有智能。** 智能来自"模型看到什么"和"模型能做什么"。所以设计的重心是**上下文的构造**与**工具面的设计**，而不是循环控制流的花哨程度。

**关键洞察二：一切状态都必须是可序列化的。** 因为要支持会话恢复、分支、压缩、跨进程 RPC、甚至"把会话搬到另一台机器继续"。Pi 的所有设计都围绕这一点。

---

## 2. 三层数据模型：这是整个设计的地基

Pi 明确区分三种"消息"，这是复刻时最容易被忽略、也最值得抄袭的一点。

```mermaid
flowchart LR
    A["① Session Log<br/>追加式条目树<br/>(可持久化、可分支)"] -->|projection| B["② Agent Messages<br/>应用层消息<br/>(含自定义角色)"]
    B -->|transformContext| B
    B -->|convertToLlm| C["③ LLM Messages<br/>provider 能读懂的消息"]
    C -->|stream| D["模型"]
    D -->|assistant message + tool calls| B
```

### 第 ① 层：会话日志（Session Log）

**只追加**的条目序列，每条有 id 和 parentId，因此天然是一棵树。保存的是**发生过的事**：用户说了什么、模型回了什么、工具返回了什么、在哪做过压缩、在哪做过手工修正。

特点：
- 永不原地修改；"编辑历史"是通过追加一条 `context_edit`（指向某条旧条目并给出替换内容）来表达的；
- "分支"只是把 leaf 指针移到旧条目上，之后新增的条目就成为新分支；
- "恢复会话"= 读日志 + 重放；
- 它是**唯一真相**（source of truth）。

### 第 ② 层：Agent Messages（应用层消息）

运行时与 UI 使用的消息类型。它**比 LLM 消息更宽**：

- 标准角色：`system` / `user` / `assistant` / `toolResult`；
- 应用自定义角色（Pi 用 TypeScript 的 declaration merging 扩展），例如：
  - `bashExecution`：用户用 `!` 直接跑的 shell 命令（模型可能看不到，取决于 `excludeFromContext`）；
  - `custom`：扩展注入的消息；
  - `compactionSummary`：压缩摘要；
  - `branchSummary`：从另一条分支切回来时的摘要。

**为什么要多这一层？** 因为"给人看的东西"和"给模型看的东西"不是一回事。工具执行的过程日志、UI 提示、用户手动执行的命令，都需要被记录、被渲染，但不一定进入模型上下文。如果只有一层，你会被迫在"污染上下文"和"丢失历史"之间二选一。

### 第 ③ 层：LLM Messages（provider 载荷）

严格的、provider 能接受的角色与结构。转换由一个**必须存在、必须纯粹**的函数完成：

```
convertToLlm(agentMessages) -> llmMessages
```

它的职责：
- 过滤掉模型不该看到的角色（UI 通知、隐藏的 bash 执行）；
- 把自定义角色降级为 `user` 文本（例如把 bash 执行渲染成 "Ran `ls`\n```...```"）；
- 保证输出的每个元素都是 provider 合法的消息。

**约定：这个函数不允许抛异常。** 它必须总返回一个安全的降级结果——因为它位于"每次请求前的关键路径"上，抛异常会让整个循环以非标准方式崩溃，破坏事件序列。

### 三层之间还有两个"变换"位置

| 位置 | 时机 | 用途 |
|---|---|---|
| `transformContext` | 每次请求前，作用在 Agent Messages 上 | 上下文裁剪、外部信息注入、token 预算控制 |
| `convertToLlm` | 紧接其后 | 角色过滤与降级 |
| `prepareRequest` | 每次请求前，可以**替换整个上下文** | 从持久化日志重建"权威上下文"，保证内存与磁盘不漂移 |

`prepareRequest` 是 Pi 里很关键的一招：**它不信任内存里的增量状态**，而是每次请求前从会话日志重新投影出规范上下文。这样"崩溃恢复""多端同步""扩展修改历史"都不会出现内存/磁盘分叉。

> 复刻建议：即使你一开始不上持久化，也**先把这三层类型定义出来**。后面加压缩、分支、RPC、UI 时，你会发现所有麻烦都被这三层隔开了。

---

## 3. 回合（Turn）：循环的真正计量单位

Pi 定义：

> **一个 turn = 一次 assistant 回复 + 该回复请求的所有工具执行 + 它们产生的 toolResult 消息。**

不是"一次 LLM 调用"（那是一次 request），也不是"用户一问一答"（那可能包含多个 turn）。

```mermaid
sequenceDiagram
    participant L as Loop
    participant M as Model
    participant T as Tools
    L->>L: turn_start
    L->>M: 请求（上下文 + 工具）
    M-->>L: assistant: "我来读文件" + toolCall(read, {path})
    L->>L: message_start/end(assistant)
    L->>T: tool_execution_start(read)
    T-->>L: tool_execution_end(result)
    L->>L: message_start/end(toolResult)
    L->>L: turn_end(assistant, [toolResult])
    Note over L: 如果还有工具调用 → 新 turn<br/>否则 → 检查 steering / follow-up / finishTurn
```

这个定义带来三个直接好处：

1. **事件边界清晰**：`turn_end` 永远携带"这条 assistant 消息 + 它的全部工具结果"，UI 可以据此渲染一整块"思考 + 操作"。
2. **中断语义明确**：中断发生在 turn 边界最安全（工具全部执行完，但还没请求下一次）。
3. **压缩的切点可定义**：只能在 turn 边界切，绝不能把 assistant 的 toolCall 和它的 toolResult 拆到两侧（provider 会拒绝，模型也会困惑）。

---

## 4. 双层循环：内层做工具，外层做排队

循环是**两层**的，这是 Pi 控制平面设计的核心。

```
pending = pollSteering()          # 用户可能在等待时已经打字
loop {                            # 外层：follow-up
    hasMoreToolCalls = true
    while hasMoreToolCalls or pending is not empty {   # 内层：工具与插话
        if lastTurn exists:
            snapshot = prepareNextTurn(lastTurn)       # 可能很慢（压缩）
            apply(snapshot)                             # 替换 context/model/thinking
            if pending is empty: pending = pollSteering()
            emit turn_start

        appendAndAnnounce(prepared + pending)           # 追加消息 + 工具清单变更声明
        pending = []

        update = prepareRequest(context)                # 从权威来源重建上下文
        apply(update)

        assistant = streamResponse(context)             # transform → convert → stream
        if assistant.stopReason in {error, aborted}:
            finishTurn(assistant); emit turn_end, agent_end; return

        results = []
        if assistant has tool calls:
            results = executeToolBatch(assistant)       # 见第 5 节
        hasMoreToolCalls = not batch.terminate

        append(results)
        decision = finishTurn(assistant, results)       # end / continue / 默认
        emit turn_end

        if decision == end: emit agent_end; return

        explicitContinue = (decision == continue)
        pending = pollSteering()
        if hasMoreToolCalls or pending not empty:
            explicitContinue = false
    }

    followUps = pollFollowUp()
    if followUps not empty: pending = followUps; continue
    if explicitContinue: explicitContinue = false; continue   # 多跑一次"纯上下文"请求
    break
}
emit agent_end
```

### 为什么要分两层？

因为**两类输入的时机完全不同**：

| 类型 | 语义 | 轮询时机 |
|---|---|---|
| **steering（插话）** | "别做这个了，改做那个" —— 立即生效，但仍要等当前 turn 的工具跑完 | 每个 turn 结束后、首次启动时 |
| **follow-up（排队）** | "做完之后再顺便…" —— 只在智能体**本来就要停下**时才注入 | 内层循环自然退出后 |

如果把两者合并成一个队列，你就必须在"注入时机"上做取舍，结果一定是其中一种语义被破坏。

### `pollSteering()` 的三个细节

1. **启动时先轮询一次**：用户可能在 agent 空闲/初始化阶段就输入了内容。
2. **长任务后补轮询**：`prepareNextTurn` 可能执行压缩，耗时很久；期间用户新打的字必须被捡起来。但**注意不能重复轮询**——如果之前已经有 pending 消息，再轮询一次就会在"一次只取一条"模式下交付两条，破坏语义。
3. **一次只取一条 vs 全部取**：队列模式（`one-at-a-time` / `all`）影响的是**在某个排空点交付多少条**，而不是何时排空。

### `finishTurn` 的三态决策

这是 Pi 里比较优雅的一个设计：turn 结束后，运行时给业务层一次"要不要继续"的机会：

- 返回 `end`：立刻结束本次 run，**不再轮询任何队列**；
- 返回 `continue`：保证**至少再请求一次模型**。如果本来就有工具结果 / steering / follow-up 会触发下一次请求，这个保证被"满足"，不会多跑；否则循环补一次"只有上下文、没有新输入"的请求；
- 返回空 / 不返回：保持默认调度（有工具调用就继续，没有就看队列）。

**为什么需要"至少再请求一次"？** 因为有些产品语义要求"模型说完话之后必须再确认一次"（例如：模型宣布完成 → 让它在新的提示下自查）。这在普通循环里很难表达——普通循环"没有工具调用就停"。

**注意**：`continue` 是无条件返回就会死循环。这是使用者的责任，文档里也明确警告了。

---

## 5. 工具执行流水线：preflight / execute / finalize

工具调用不是一个 `call()`，而是**三段式**的流水线。这是复刻时最值得照搬的抽象之一。

```mermaid
flowchart TD
    A["收到 toolCall(id, name, args)"] --> B["准备阶段 preflight"]
    B --> B1["解析工具名 → 找不到则 error 结果"]
    B1 --> B2["参数兼容层 prepareArguments"]
    B2 --> B3["按 JSON Schema 校验 → 失败则 error 结果"]
    B3 --> B4["beforeToolCall 钩子<br/>(权限、沙箱、审计)"]
    B4 -->|block| B5["error 结果（可带 terminate）"]
    B4 -->|allow| C["执行阶段 execute"]
    C --> C1["真实副作用<br/>可流式上报 partial result"]
    C1 --> D["收尾阶段 finalize"]
    D --> D1["afterToolCall 钩子<br/>(改写内容、补审计字段、标记 terminate)"]
    D1 --> E["emit tool_execution_end"]
    E --> F["生成 toolResult 消息<br/>emit message_start/end"]
```

### 三个关键决策

**① 只有 preflight 阶段串行。** 在并行模式下：
- 准备/校验/权限检查是**顺序**做的（因为 `beforeToolCall` 可能修改共享状态，且它需要看到稳定的上下文）；
- 真正执行是**并发**的；
- `tool_execution_end` 事件按**完成顺序**发出（UI 能立即看到哪个先完成）；
- 但 toolResult **消息**按 assistant 的**原始顺序**写入（保证 transcript 确定、可重放）。

这个"事件顺序 ≠ 存储顺序"的分离非常实用：用户体验要即时，数据一致性要稳定。

**② 参数校验必须发生在任何副作用之前。** 否则模型生成半个参数就会造成破坏。Pi 还有一个专门处理：**当 assistant 消息因为输出 token 上限被截断（`stopReason == "length"`）时，整批工具调用全部直接失败**——因为流式 JSON 抢救解析器可能"成功"解析出合法但实际被截断的参数，那比直接失败更危险。

**③ 失败返回结果，失败也"是可以被投票的"。** 工具抛异常 → 转成 `isError: true` 的 toolResult。而任何环节（工具本身、被 block 的钩子、收尾钩子）都可以设置 `terminate: true`，表示"这批跑完就停"。

**终止条件是"一致同意"**：

```
batch.terminate = (结果非空) and (所有结果的 terminate 都为 true)
```

混合批次（有的想停、有的不想）继续跑。这是一个"保守的投票"——避免一个工具擅自终止整个 agent。

> 复刻建议：这一段几乎可以原样抽象成接口：
> ```
> prepare(call) -> Prepared | ImmediateError
> execute(prepared, onUpdate) -> Outcome
> finalize(prepared, outcome) -> Outcome
> ```
> 之后无论是 MCP 工具、内置文件工具、还是"工具调用工具"（如 Pi 的 codemode），都走同一条流水线，权限钩子自动对所有调用生效。

---

## 6. 工具输出与上下文的"物理约束"

模型上下文是有限资源，工具输出是无限的。Pi 的处理方式值得单独列一节，因为它属于"不做就等着炸"的部分：

| 问题 | 处理方式 |
|---|---|
| 工具输出超大（如 `cat` 一个 10MB 日志） | 截断到行数/字节上限，把完整输出写入临时文件，**在结果里告诉模型完整输出的路径**，模型可以再用 `read` 按 offset/limit 读 |
| 读取超大文件 | 支持 `offset` + `limit` 分段读，流式读取时只保留将要展示的行 |
| 文件编辑冲突 | 同一文件的变更操作**按文件路径串行**（进程内 promise 队列），不同文件仍可并行 |
| 编辑基于"精确原文匹配" | 用 `oldText` 唯一匹配 + 多处不重叠编辑，而不是行号（行号会因前一次编辑漂移） |
| 模型参数被截断 | 整批工具调用失败，提示模型"重新发起，参数可能不完整" |

**核心原则：信息不丢弃，只"降级引用"。** 截断不是"扔掉"，而是"把主体放到可寻址的位置，把指针交给模型"。这既省 token，又保留了模型的二次检索能力。这是编码智能体能长时间工作的关键。

---

## 7. 提示词也是状态：可重放的 system message

这是 Pi 最有辨识度的设计，也是最容易被复刻者忽略的。

### 问题

传统做法是：维护一个 `systemPrompt` 字符串，每次请求把它放在最前面。于是：

- 会话中途改了提示（加载了技能、工具集变了、切了模型），怎么办？
- 恢复会话时，怎么知道"当时用的是哪版提示"？
- 压缩后，system prompt 属于"被压缩的前缀"还是"保留的头部"？

### 解法：把 system message 当成**可重放的补丁序列**

- transcript 的**第一条 system 消息**声明完整的提示与工具集；
- **后续的 system 消息是补丁**：
  - `content`：追加指令（从此刻起生效）；
  - `sections`：按**名字**替换/删除具名段落（`null` = 删除）；
  - `toolsAdded` / `toolsRemoved`：声明工具集的增量变更。

于是：

```
当前提示 = replay(所有 system 消息)
```

- `agent.state.systemPrompt` 是**只读**的，读取时就地重放；
- 要改提示？追加一条 system 消息，而不是改字段；
- 恢复会话？历史里就有完整的"提示演化史"；
- provider 不支持"对话中途的 system 消息"？适配层在发送前把多条 system 消息**折叠**成一条头部的（Pi 的 `resolveTranscript` 就是干这个的）。

### 另一个细节：工具集的"声明"与"可执行"分离

- `context.tools` = 运行时**能执行**的工具（实现）；
- transcript 的 system 消息 = 模型**被允许调用**的工具（声明）。

每次请求前，循环对比两者，把差异变成一条 `toolsAdded`/`toolsRemoved` 的 system 消息。这样：

- 模型永远不会"看到"一个无法执行的工具；
- 扩展动态增删工具时，变更对模型是**显式可见**的（而不是悄悄发生）；
- 重放 transcript 就能精确还原"那一刻模型眼中的工具面"。

> 复刻建议：如果你不想做完整的补丁系统，**至少做到"工具集变更时向模型发一条说明消息"**。否则模型会反复调用一个已经被移除的工具，或者完全不知道新工具的存在。

### 技能（Skills）的渐进披露

Pi 的技能机制是这套思想的延伸：

- 启动时系统提示里只放**技能的名字 + 描述 + 文件路径**（几十个 token）；
- 模型判断"这个任务匹配某技能"时，**自己用 read 工具去读 SKILL.md**；
- 于是技能的完整正文只在需要时才进入上下文。

这本质上是**把"上下文加载"本身变成了一个工具调用**。推广开来：任何"大块可选知识"都不该静态塞进 system prompt，而该做成"索引 + 按需读取"。

---

## 8. 上下文预算与压缩（Compaction）

### 触发条件

```
shouldCompact = 估算上下文 token > 模型上下文窗口 - 预留 token
```

- 用**最后一次 assistant 的 usage** 作为起点，加上其后新增消息的估算（chars/4，故意高估）；
- 如果 `usage` 是在一次压缩/上下文编辑之前采集的，就**不再信任**它，改为全量估算（因为历史已被改写）。

### 压缩算法（概念版）

```mermaid
flowchart TD
    A["当前分支的投影消息"] --> B{"超阈值?"}
    B -->|否| Z["不压缩"]
    B -->|是| C["找切点：从尾部向前累积<br/>直到 >= keepRecentTokens"]
    C --> D{"切点是否落在<br/>turn 中间?"}
    D -->|否| E["摘要 = 切点之前的全部历史"]
    D -->|是| F["拆成两段：<br/>历史摘要 + 当前 turn 前缀摘要"]
    F --> G["合并为一份摘要"]
    E --> G
    G --> H["摘要 + 保留尾部<br/>= 新的规范上下文"]
    H --> I["作为新的 compaction 条目<br/>追加到会话日志"]
```

关键点：

1. **切点只能在 turn 边界**。若不得不切在 turn 中间，则对"当前 turn 的前缀"单独生成一份"进度检查点"摘要，再与历史摘要拼接。
2. **压缩不是删除历史**，而是**追加一条"从这里之前的都折叠成摘要"的条目**。原始消息仍在日志里，可用于审计、导出、回溯。
3. **摘要要携带结构化信息**：Pi 会把"读过哪些文件、改过哪些文件"从历史中提取出来，附加在摘要末尾。这样压缩后模型仍知道"我碰过哪些文件"，不必重新探索。
4. **摘要本身用一次独立的 LLM 调用生成**（不启用 prompt caching，避免污染主会话的缓存前缀）。

> 复刻的最低要求：**保留最近 N 个 turn 原文 + 一份摘要 + 一份"已涉及文件"清单**。这三样能覆盖 90% 的压缩收益。

---

## 9. 事件流：UI 是状态的投影，而不是状态的所有者

Pi 把所有生命周期变化都表达成**有序事件**：

```
agent_start
turn_start
  message_start(user)  message_end(user)
  message_start(assistant)
  message_update(...)   ← 流式增量（仅 assistant）
  message_end(assistant)
  tool_execution_start
  tool_execution_update ← 工具流式进度
  tool_execution_end
  message_start(toolResult) message_end(toolResult)
turn_end
agent_end
```

### 三条不变量

1. **事件顺序即事实顺序**。UI 只需按序消费，不需要自己去猜状态。
2. **`agent_end` 是最后一个事件，但 run 未必结束**。Pi 规定：`agent_end` 的**异步监听器**必须全部完成后，agent 才算 idle。这让"落盘会话""上报指标"这类收尾工作能可靠地纳入一次 run 的生命周期。
3. **监听器按注册顺序依次 await**。这是一个"屏障"语义：前面的监听器处理完，后面才收到事件。

> 注意 Pi 文档里的一个微妙差别：**低层的 `agentLoop()` 返回的异步事件流是"观察性"的**——它保证顺序，但不等待你的处理完成就继续下一阶段。需要"消息处理作为工具预检的屏障"时，要用 `Agent` 类而不是裸循环。这是一个很诚实的 API 分层：底层给最大吞吐，上层给确定性。

### 状态归约

`Agent` 把事件归约成状态：`isStreaming`、`streamingMessage`、`pendingToolCalls`、`errorMessage`。**这些状态都可以由事件重放得出**，所以它们不是真相，只是缓存。这个"事件是源、状态是投影"的关系，让 UI 开发变得非常简单。

---

## 10. 结算（Settlement）与中断

### 一次 run 的完整生命周期

```
prompt() / continue()
  → 设置 isStreaming = true
  → 运行循环
  → （成功）事件流自然结束
  → （失败）合成一条 assistant 错误消息，并补发标准事件序列
  → 等待 agent_end 监听器完成
  → isStreaming = false，run 结束
```

### 失败的处理方式：**不要抛**

- **provider 层失败**（网络、限流、模型错误）：编码进流的终止事件 → 一条 `stopReason: "error"` 的 assistant 消息；
- **工具失败**：转成 `isError: true` 的 toolResult；
- **循环内部意外异常**：由 `Agent` 捕获，合成一条 `stopReason: "error"` 的 assistant 消息，然后按正常事件序列"演"一遍（message_start → message_end → turn_end → agent_end）。

为什么？因为**上层（UI、RPC、会话持久化）只应该处理一种数据形状**：消息与事件。如果一半失败是异常、一半失败是消息，调用方就得写两套逻辑，而且很容易漏掉"持久化失败状态"。

### 中断（abort）

`abort()` 触发一个贯穿全链路的取消信号：

- 流式请求被取消 → 得到 `stopReason: "aborted"`；
- 未开始执行的工具 → 直接返回 "Operation aborted" 的错误结果（**而不是跳过**，因为每个 toolCall 必须有一条对应结果，否则 transcript 非法）；
- 钩子拿到同一个信号，自行决定如何响应；
- `aborted` 与 `error` 一样，是**硬退出**：`finishTurn` 的决策被忽略。

**注意那个"而不是跳过"**：很多实现会在中断时丢弃未执行的工具调用，结果 transcript 里出现"有 toolCall 没有 toolResult"的非法状态，导致下次请求被 provider 拒绝。这是复刻时的经典坑。

---

## 11. 会话日志：追加、分支、投影

```mermaid
flowchart LR
    A["entry: message(user)"] --> B["entry: message(assistant)"]
    B --> C["entry: message(toolResult)"]
    C --> D["entry: compaction<br/>(summary + firstKeptEntryId)"]
    D --> E["entry: message(user)"]
    E --> F["entry: message(assistant)"]
    B -.branch.-> G["entry: context_edit(指向 B)"]
    G --> H["entry: message(user) 新分支"]
```

- **追加**：所有写入都是新条目；
- **分支**：移动 leaf 指针，后续条目自然形成新分支；旧分支不删除；
- **投影（projection）**：从 root 走到 leaf，沿途应用压缩（丢弃被折叠的前缀、插入摘要）与上下文编辑（替换目标条目的内容），得到"当前模型应看到的规范消息"；
- **会话恢复** = 读日志 + 投影。

**为什么用树而不是线？** 因为"回退重试"是编码智能体的高频操作。用户想从三步之前换个思路继续。线性历史下你只能复制/截断；树形日志下只是移动一个指针。

> 复刻建议：如果第一版不做分支，**也请用"追加日志 + 投影函数"的结构**。投影函数是纯函数（entry 列表 → 消息列表），它让你后面加压缩、编辑、导出、多端同步都变成"改投影规则"，而不是"改状态管理"。

---

## 12. 可扩展性：钩子清单

Pi 的扩展面几乎全部集中在"循环的几个缝隙"里。复刻时按这个清单留口子，基本不会返工：

| 钩子 | 时机 | 能做什么 |
|---|---|---|
| `beforeToolCall` | 参数校验后、执行前 | 阻止执行、给模型返回自定义原因、标记 terminate |
| `afterToolCall` | 执行后、事件发出前 | 改写内容/详情/错误标记、补审计信息、标记 terminate |
| `transformContext` | 每次请求前 | 裁剪、注入、预算控制 |
| `convertToLlm` | 请求前 | 角色过滤与降级 |
| `prepareRequest` | **每次**请求前（含第一次） | 用权威来源替换整个上下文（例如从日志重建） |
| `prepareNextTurn` | 上一 turn 结束后、下一 turn 开始前 | 换模型、换思考等级、注入消息、执行压缩 |
| `finishTurn` | assistant + 工具结果都定稿后、`turn_end` 前 | `end` / `continue` / 默认 |
| `getSteeringMessages` | 每个 turn 结束、启动时 | 提供插话 |
| `getFollowUpMessages` | 将要停止时 | 提供排队任务 |
| `streamFn` | 每次模型调用 | 换 provider / 走代理 / 换传输 |
| `getApiKey` | 每次请求前 | 刷新短期 token |

**设计心法：钩子只放在"阶段边界"上，而不是"阶段内部"。** 这使得每个钩子的契约简单（输入是一份不可变快照，输出是一个决策或补丁），也让实现者可以替换任意一层而不影响其他层。

Pi 在更上层（`coding-agent`）还提供了扩展事件（`before_agent_start`、`turn_start`、`turn_end`、`tool_call`、`before_provider_request` 等），以及"工具可以调用工具"的嵌套调用——后者仍然走同一条工具流水线，所以权限钩子对嵌套调用自动生效。这个设计值得记：**不要在流水线旁边开小路**。

---

## 13. 复刻路线图

按这个顺序实现，每一步都是可运行、可验证的：

### 阶段 1：最小可用循环（半天）

```
定义：
  Message      = { role, content, ... }
  ToolCall     = { id, name, arguments }
  ToolResult   = { toolCallId, content, isError }

loop:
  payload = convertToLlm(history)
  response = model(payload, tools)
  history.append(response)
  if response.toolCalls is empty: break
  for call in response.toolCalls:
      result = runTool(call)          # 异常 → isError 结果
      history.append(result)
```

验证：能完成"读文件 → 改文件 → 跑测试 → 报告"。

### 阶段 2：装配线（一天）

- 参数 schema 校验（在任何副作用之前）；
- `beforeToolCall` / `afterToolCall`；
- 顺序 / 并行两种执行模式；
- 每个 toolCall 必有一条 toolResult（中断也不能漏）；
- 事件流：`turn_start/turn_end/message_*/tool_execution_*`。

### 阶段 3：控制平面（一天）

- steering 队列 + follow-up 队列，各自的轮询时机；
- `finishTurn` 三态；
- `continue()`（从已有上下文继续，不新增用户消息）；
- abort 信号贯穿。

### 阶段 4：上下文工程（两到三天）

- 三层消息模型 + `transformContext` + `convertToLlm`；
- 工具输出截断 + 完整输出落盘 + 指针回传；
- 压缩：阈值 → turn 边界切点 → 摘要 → 保留尾部 → 追加压缩条目；
- system prompt 的补丁化（至少支持 `sections` 与工具集变更声明）。

### 阶段 5：持久化与分支（按需）

- 追加式日志 + parentId + leaf 指针；
- 投影函数（纯函数）；
- 会话恢复、分支、上下文编辑。

### 一个可以直接套用的接口骨架

```
interface AgentRuntime {
  // 控制
  prompt(messages): Awaitable<void>
  continue(): Awaitable<void>            // 要求尾部是 user / toolResult
  steer(message): void
  followUp(message): void
  abort(): void
  waitForIdle(): Awaitable<void>

  // 观察
  subscribe(handler): Unsubscribe        // 有序、可 await
  state: Readonly<AgentState>

  // 可替换策略
  convertToLlm: (msgs) -> llmMsgs
  transformContext?: (msgs, signal) -> msgs
  prepareRequest?: (ctx, signal) -> Patch
  prepareNextTurn?: (turn, signal) -> Patch
  finishTurn?: (turn, signal) -> Decision
  beforeToolCall?: (ctx, signal) -> Block | void
  afterToolCall?: (ctx, signal) -> Override | void
  streamFn: (model, ctx, options) -> EventStream
}
```

---

## 14. 十四个"不做就会踩坑"的检查项

1. **toolCall 与 toolResult 必须一一对应**，包括中断、校验失败、工具不存在的情况。
2. **参数校验必须在副作用之前**；截断的模型输出整批失败，不要"抢救"。
3. **工具失败转成消息**，不要让异常穿透循环。
4. **事件顺序固定**，状态由事件归约得出，不要双写。
5. **并行执行时，事件按完成序、存储按源序**。
6. **turn 边界是压缩与插话的唯一安全切点**。
7. **压缩是追加语义**，不是删除历史。
8. **摘要要带结构化信息**（改过/读过的文件），否则压缩后模型会重复劳动。
9. **工具集变更要显式告知模型**（system 消息），不要静默。
10. **system prompt 只读、可重放**；改提示 = 追加补丁消息。
11. **长任务（压缩、摘要）前后要补轮询用户输入**，但不要在一次排空点交付两条。
12. **`continue` 语义要区分"再请求一次"和"有输入才请求"**，否则要么死循环，要么该确认时不确认。
13. **abort 之后仍要为每个未执行的工具生成 aborted 结果**。
14. **上下文重建要来自权威来源**，不要信任内存里的增量状态（至少在持久化引入之后）。

---

## 15. 取舍与边界：Pi 刻意"不做"的事

理解一个设计，同样要理解它拒绝什么。Pi 的 README 明确说它有意不做 sub-agent、plan mode 等——这些被留给扩展层。对应到循环设计上：

- **循环不理解"计划"**。计划只是模型输出的一段文本，或扩展注入的一条消息。
- **循环不理解"子智能体"**。子智能体 = 一个工具，其内部又是另一个循环。因为工具流水线是统一的，所以嵌套调用天然获得权限、审计、终止语义。
- **循环不认识具体 provider**。所有 provider 差异被压在 `streamFn` 与"消息折叠"适配层里。
- **循环不认识 UI**。UI 只订阅事件。

这种"循环只做最少的事，其余都在边界上以策略形式注入"的取向，正是它能被任意语言灵魂复刻的原因：**你要复刻的不是一段代码，而是一组边界。**

---

## 结语

如果把 Pi 的 agent loop 压缩成一张图：

```mermaid
flowchart TB
    subgraph Truth["真相"]
        LOG["追加式会话日志"]
    end
    subgraph Runtime["运行时"]
        PROJ["投影：日志 → 应用消息"]
        CTX["上下文变换 + 压缩"]
        LLM["LLM 载荷"]
        LOOP["双层循环<br/>turn = 回复 + 工具"]
        Q["steering / follow-up 队列"]
        EV["有序事件流"]
    end
    LOG --> PROJ --> CTX --> LLM --> LOOP
    LOOP -->|追加 assistant / toolResult| LOG
    Q --> LOOP
    LOOP --> EV --> UI["UI / RPC / 持久化"]
```

真正需要记住的是四句话：

1. **消息是唯一的真相，状态只是投影。**
2. **turn 是唯一的调度单位，边界是唯一的中断点。**
3. **失败是数据，不是异常。**
4. **所有能力都通过"边界上的钩子"注入，而不是写进循环内部。**

抓住这四句，无论用 Go 的 channel、Rust 的 async stream、Python 的 asyncio、还是 Java 的 CompletableFuture，你都能复刻出一个"灵魂一致"的 agent loop。
