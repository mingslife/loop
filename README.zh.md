# Loop

[![GoDoc](https://pkg.go.dev/badge/github.com/mingslife/loop?status.svg)](https://pkg.go.dev/github.com/mingslife/loop?tab=doc)
[![MIT License](https://img.shields.io/badge/license-MIT-brightgreen.svg)](https://opensource.org/licenses/MIT)
[![codecov](https://codecov.io/github/mingslife/loop/graph/badge.svg?token=7k5PEUG4Mj)](https://codecov.io/github/mingslife/loop)

[English](README.md) | 中文

最小的 agent loop 实现。灵感来自于 [Pi](https://github.com/earendil-works/pi) 和 [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness)。

设计解析见 [docs/agent-loop.md](docs/agent-loop.md)。

## 它做什么

一个 agent 的本质是一个循环：把对话历史交给模型 → 模型返回文本或工具调用 → 执行工具并写回结果 → 再交给模型。`loop` 提供这个骨架，各能力通过接口与选项装配：

| 装配点 | 作用 |
|---|---|
| `Model` | 一次模型调用：`Generate(ctx, Request) (Completion, error)` |
| `Tool` | 一个工具：`Schema() ToolSchema` + `Execute(ctx, args)` |
| `Subscriber` | 消费 `run/turn/text/reasoning/tool` 事件流，用于渲染、日志或落盘 |

## 核心特性

- **消息是唯一真相**：只追加的 transcript 是运行时状态，也是模型上下文的唯一来源；`Transcript()` 返回浅拷贝，调用方不得修改。
- **turn 是调度单位**：`FinishStop` 结束本次 run，`FinishToolCalls` 执行工具后继续，`FinishLength` 时整批工具落定错误结果并让模型重试。
- **失败归一到消息**：模型调用失败、工具返回错误、工具 panic 都会变成消息进入 transcript，由上层按数据消费。
- **调用与结果严格配对**：每个 `ToolCall` 对应一条 tool 消息，中止时同样逐条落定。
- **思考与输出分离**：`reasoning` 与 `text` 是两条平行通道，支持流式推送，并一同保留在 transcript 中。
- **工具输出原样入上下文**：`Execute` 返回什么，tool 消息就是什么；裁剪、截断等策略由工具实现自己完成。

## 安装

```bash
go get -u github.com/mingslife/loop
```

## 用法

```go
a := loop.New(model, []loop.Message{
	{Role: loop.RoleSystem, Text: systemPrompt}, // 初始消息，如 system prompt
},
	loop.WithTools(myTool{}), // 注册可调用的工具
	loop.WithSubscriber(render), // 订阅事件流
)

if err := a.Run(ctx, "帮我看下当前目录"); err != nil {
	// error 仅表示调用方式有误（如空输入）；
	// 运行期失败已经成为消息。
}

for _, m := range a.Transcript() { // 历史浅拷贝，勿修改
	_ = m
}
```

实现一个工具：

```go
type Clock struct{}

func (Clock) Schema() loop.ToolSchema {
	return loop.ToolSchema{
		Name:        "now",
		Description: "返回当前时间", // 无参数，Parameters 置空
	}
}

func (Clock) Execute(ctx context.Context, _ json.RawMessage) (string, error) {
	return time.Now().Format(time.RFC3339), nil
}
```

实现 `Model` 时，把消息翻译成目标接口的载荷（`Parameters` 声明列表翻译为 provider 的 JSON Schema），把流式增量通过 `OnText` / `OnReasoning` 回调送出，最后返回聚合后的 `Completion`。

## 事件流

一次 run 内事件按固定顺序发出，三类内容共用 `start → delta → end` 形状：

```
run/start
  message(user)
  turn/start
    reasoning/start → reasoning/delta… → reasoning/end
    text/start      → text/delta…      → text/end
    message(assistant)
    tool/start      → tool/delta        → tool/end → message(tool)
  turn/end
run/end
```

`end` 事件携带该段完整内容；适配实现只回填 `Completion` 时，核心会补发 `start → delta(全文) → end`，事件形状保持稳定。

## 许可

[MIT](LICENSE)
