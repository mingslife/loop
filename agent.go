package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type Agent struct {
	model      Model
	tools      map[string]Tool
	toolNames  []string // 注册序，保证每轮工具声明顺序稳定
	transcript []Message
	subscriber func(Event)
	maxTurns   int // 0 表示不限
}

func New(model Model, systemPrompt string, opts ...Option) *Agent {
	a := &Agent{
		model:      model,
		tools:      make(map[string]Tool),
		subscriber: func(Event) {},
	}
	for _, opt := range opts {
		opt(a)
	}
	a.transcript = append(a.transcript, Message{Role: RoleSystem, Text: systemPrompt})
	return a
}

// Transcript 返回浅拷贝，调用方不得修改返回的消息。
func (a *Agent) Transcript() []Message {
	return append([]Message(nil), a.transcript...)
}

// Run 执行一次完整的 agent run。运行时失败一律编码为消息并正常返回；
// 返回 error 仅用于调用方式错误（空输入）。
func (a *Agent) Run(ctx context.Context, input string) error {
	if input == "" {
		return ErrEmptyInput
	}
	a.emit(Event{Kind: EventRunStart})
	defer a.emit(Event{Kind: EventRunEnd})
	a.append(Message{Role: RoleUser, Text: input})

	for turn := 0; ctx.Err() == nil; turn++ {
		if a.maxTurns > 0 && turn >= a.maxTurns {
			// 失败即数据：达到上限不是异常，落定一条错误消息后正常收尾，
			// 与 FinishLength 同一处理模式；订阅者能看到完整的 run/end。
			a.append(Message{Role: RoleAssistant, Text: ErrMaxTurns.Error(), Stop: FinishError})
			return nil
		}
		a.emit(Event{Kind: EventTurnStart})
		// 不变量：turn/start 与 turn/end 严格配对——纯文本收尾、模型报错、
		// ctx 中止都必须发出 turn/end，与 run/end 同样用 defer 兜底。
		if done := a.runTurn(ctx); done {
			return nil
		}
	}
	return nil
}

// runTurn 执行一轮「模型回复 → 工具执行」。返回 true 表示整个 run 应结束。
func (a *Agent) runTurn(ctx context.Context) bool {
	defer a.emit(Event{Kind: EventTurnEnd})

	reasoning := &streamPhase{start: EventReasoningStart, delta: EventReasoningDelta, end: EventReasoningEnd}
	text := &streamPhase{start: EventTextStart, delta: EventTextDelta, end: EventTextEnd}

	completion, err := a.model.Generate(ctx, Request{
		Messages: a.transcript,
		Tools:    a.schemas(),
		OnText: func(d string) {
			// 思考先于输出：首个文本增量意味着思考段已结束。
			reasoning.close(a, "")
			text.push(a, d)
		},
		OnReasoning: func(d string) { reasoning.push(a, d) },
	})
	if err != nil {
		// 失败时也要闭合已开启的内容流，订阅者不会悬在半途。
		reasoning.close(a, "")
		text.close(a, "")
		a.append(errorMessage(ctx, err))
		return true
	}
	reasoning.close(a, completion.Reasoning)
	text.close(a, completion.Text)

	a.append(Message{
		Role:      RoleAssistant,
		Text:      completion.Text,
		Reasoning: completion.Reasoning,
		ToolCalls: completion.ToolCalls,
		Stop:      completion.Stop,
	})

	if len(completion.ToolCalls) == 0 {
		return true
	}
	// 不变量：每个 toolCall 必有一条结果——截断批次也要逐条落定错误结果，
	// 然后继续循环，让模型基于错误信息重新发起。
	for _, call := range completion.ToolCalls {
		a.append(a.execute(ctx, call, completion.Stop == FinishLength))
	}
	return completion.Stop == FinishStop
}

// streamPhase 为一类流式内容补齐 start / delta / end：
// 首帧 delta 前发 start；适配层未逐段推送但给出了完整内容时补发一次 delta，
// 保证 delta 之和恒等于 end 携带的内容。
type streamPhase struct {
	start, delta, end EventKind
	started           bool
	closed            bool
	buf               strings.Builder
}

func (p *streamPhase) push(a *Agent, d string) {
	if d == "" || p.closed {
		return
	}
	if !p.started {
		a.emit(Event{Kind: p.start})
		p.started = true
	}
	p.buf.WriteString(d)
	a.emit(Event{Kind: p.delta, Delta: d})
}

func (p *streamPhase) close(a *Agent, final string) {
	if p.closed {
		return
	}
	p.closed = true
	if !p.started {
		if final == "" {
			return
		}
		a.emit(Event{Kind: p.start})
		a.emit(Event{Kind: p.delta, Delta: final})
	} else if p.buf.Len() == 0 && final != "" {
		a.emit(Event{Kind: p.delta, Delta: final})
	}
	if final == "" {
		final = p.buf.String()
	}
	a.emit(Event{Kind: p.end, Delta: final})
}

func (a *Agent) execute(ctx context.Context, call ToolCall, truncated bool) Message {
	a.emit(Event{Kind: EventToolStart, Call: &call})
	text, err := a.runTool(ctx, call, truncated)
	if err != nil {
		if text != "" {
			text += "\n"
		}
		text += err.Error()
	}
	msg := Message{
		Role:       RoleTool,
		ToolCallID: call.ID,
		Text:       text,
		IsError:    err != nil,
	}
	a.emit(Event{Kind: EventToolDelta, Call: &call, Delta: msg.Text})
	a.emit(Event{Kind: EventToolEnd, Call: &call, Message: &msg})
	return msg
}

// runTool 是 preflight + execute：所有检查都发生在副作用之前，
// 所有失败（含 panic）都归一化为 error，绝不穿透循环。
func (a *Agent) runTool(ctx context.Context, call ToolCall, truncated bool) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			text, err = "", fmt.Errorf("%w: %v", ErrToolPanic, r)
		}
	}()

	if truncated {
		// 截断输出里"抢救"出的参数可能看似合法实则残缺，比直接失败更危险。
		return "", ErrTruncatedToolArgs
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	tool, ok := a.tools[call.Name]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownTool, call.Name)
	}
	if !json.Valid(call.Arguments) {
		return "", ErrInvalidToolArgs
	}
	return tool.Execute(ctx, call.Arguments)
}

// errorMessage 把调用失败合成一条错误 assistant 消息，让失败以数据形式留在 transcript 里。
func errorMessage(ctx context.Context, err error) Message {
	stop := FinishError
	if ctx.Err() != nil {
		stop = FinishAborted
	}
	return Message{Role: RoleAssistant, Text: err.Error(), Stop: stop}
}

func (a *Agent) schemas() []ToolSchema {
	out := make([]ToolSchema, 0, len(a.toolNames))
	for _, name := range a.toolNames {
		out = append(out, a.tools[name].Schema())
	}
	return out
}

func (a *Agent) append(m Message) {
	a.transcript = append(a.transcript, m)
	a.emit(Event{Kind: EventMessage, Message: &m})
}

func (a *Agent) emit(e Event) { a.subscriber(e) }
