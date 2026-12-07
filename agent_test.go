package loop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// scriptedModel 按脚本逐回合应答，用假模型验证循环本身的不变量。
type scriptedModel struct {
	replies []Completion
	err     error
	turn    int
}

func (m *scriptedModel) Generate(_ context.Context, _ Request) (Completion, error) {
	if m.err != nil {
		return Completion{}, m.err
	}
	r := m.replies[m.turn]
	m.turn++
	return r, nil
}

type echoTool struct{ panic bool }

func (echoTool) Schema() ToolSchema { return ToolSchema{Name: "echo"} }
func (t echoTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	if t.panic {
		panic("boom")
	}
	return string(args), nil
}

func call(id string) ToolCall {
	return ToolCall{ID: id, Name: "echo", Arguments: json.RawMessage(`{}`)}
}

func toolResults(msgs []Message) map[string]Message {
	out := map[string]Message{}
	for _, m := range msgs {
		if m.Role == RoleTool {
			out[m.ToolCallID] = m
		}
	}
	return out
}

func TestToolCallResultPairing(t *testing.T) {
	m := &scriptedModel{replies: []Completion{
		{ToolCalls: []ToolCall{call("a"), {ID: "b", Name: "ghost"}}, Stop: FinishToolCalls},
		{Text: "done", Stop: FinishStop},
	}}
	a := New(m, "sys", WithTools(echoTool{}))
	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	results := toolResults(a.Transcript())
	if len(results) != 2 || results["a"].IsError {
		t.Fatalf("每个 toolCall 必须恰有一条结果: %v", results)
	}
	if !results["b"].IsError {
		t.Fatal("未知工具应产生错误结果而非缺失")
	}
}

func TestTruncatedBatchFailsThenRetries(t *testing.T) {
	m := &scriptedModel{replies: []Completion{
		{ToolCalls: []ToolCall{call("a"), call("b")}, Stop: FinishLength},
		{Text: "recovered", Stop: FinishStop},
	}}
	a := New(m, "sys", WithTools(echoTool{}))
	_ = a.Run(context.Background(), "hi")
	results := toolResults(a.Transcript())
	if len(results) != 2 || !results["a"].IsError || !results["b"].IsError {
		t.Fatal("截断批次应整批失败")
	}
	if m.turn != 2 {
		t.Fatal("整批失败后应继续循环让模型重试")
	}
}

func TestAbortStillProducesResults(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	m := &scriptedModel{replies: []Completion{
		{ToolCalls: []ToolCall{call("a"), call("b")}, Stop: FinishToolCalls},
	}}
	a := New(m, "sys", WithTools(cancelOnExecute{cancel}))
	_ = a.Run(ctx, "hi")
	results := toolResults(a.Transcript())
	if len(results) != 2 {
		t.Fatal("中止后未执行的工具也必须有结果，否则 transcript 非法")
	}
	if !results["b"].IsError {
		t.Fatal("被中止的调用应标记为错误结果")
	}
}

type cancelOnExecute struct{ cancel context.CancelFunc }

func (cancelOnExecute) Schema() ToolSchema { return ToolSchema{Name: "echo"} }
func (c cancelOnExecute) Execute(context.Context, json.RawMessage) (string, error) {
	c.cancel()
	return "first done", nil
}

func TestFailuresAreData(t *testing.T) {
	a := New(&scriptedModel{err: errors.New("network down")}, "sys")
	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatal("provider 失败不应穿透为异常")
	}
	last := a.Transcript()[len(a.Transcript())-1]
	if last.Role != RoleAssistant || last.Stop != FinishError {
		t.Fatalf("失败应编码为 assistant 错误消息: %+v", last)
	}

	a = New(&scriptedModel{replies: []Completion{
		{ToolCalls: []ToolCall{call("a")}, Stop: FinishToolCalls},
		{Text: "ok", Stop: FinishStop},
	}}, "sys", WithTools(echoTool{panic: true}))
	_ = a.Run(context.Background(), "hi")
	r := toolResults(a.Transcript())["a"]
	if !r.IsError || !strings.Contains(r.Text, "boom") {
		t.Fatal("工具 panic 应归一化为错误结果")
	}
}

// bigTool 返回固定的大输出，用于验证核心原样透传工具结果。
type bigTool struct{ out string }

func (bigTool) Schema() ToolSchema { return ToolSchema{Name: "big"} }
func (t bigTool) Execute(context.Context, json.RawMessage) (string, error) {
	return t.out, nil
}

func runBig(t *testing.T, out string, opts ...Option) string {
	t.Helper()
	m := &scriptedModel{replies: []Completion{
		{ToolCalls: []ToolCall{{ID: "a", Name: "big", Arguments: json.RawMessage(`{}`)}}, Stop: FinishToolCalls},
		{Text: "ok", Stop: FinishStop},
	}}
	a := New(m, "sys", append([]Option{WithTools(bigTool{out})}, opts...)...)
	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	return toolResults(a.Transcript())["a"].Text
}

func TestToolOutputPassedThroughVerbatim(t *testing.T) {
	out := strings.Repeat("x", 1<<16)
	if text := runBig(t, out); text != out {
		t.Fatalf("核心应原样保留工具输出: %d 字节", len(text))
	}
}

// reasoningModel 依次通过 OnReasoning / OnText 推送增量，并回填 Completion。
type reasoningModel struct{}

func (reasoningModel) Generate(_ context.Context, req Request) (Completion, error) {
	if req.OnReasoning != nil {
		req.OnReasoning("想")
		req.OnReasoning("一想")
	}
	if req.OnText != nil {
		req.OnText("答")
	}
	return Completion{Reasoning: "想一想", Text: "答", Stop: FinishStop}, nil
}

func TestReasoningKeptInTranscriptAndEmitted(t *testing.T) {
	var kinds []EventKind
	a := New(reasoningModel{}, "sys", WithSubscriber(func(e Event) { kinds = append(kinds, e.Kind) }))
	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}

	last := a.Transcript()[len(a.Transcript())-1]
	if last.Role != RoleAssistant || last.Reasoning != "想一想" || last.Text != "答" {
		t.Fatalf("思考与输出应分别落进 assistant 消息: %+v", last)
	}

	var reasoning int
	for _, k := range kinds {
		if k == EventReasoningDelta {
			reasoning++
		}
	}
	if reasoning != 2 {
		t.Fatalf("每个思考增量都应发出 reasoning/delta 事件: %d", reasoning)
	}
}

func TestStreamEventsOrdered(t *testing.T) {
	var kinds []EventKind
	a := New(reasoningModel{}, "sys", WithSubscriber(func(e Event) { kinds = append(kinds, e.Kind) }))
	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}

	want := []EventKind{
		EventRunStart, EventMessage, EventTurnStart,
		EventReasoningStart, EventReasoningDelta, EventReasoningDelta, EventReasoningEnd,
		EventTextStart, EventTextDelta, EventTextEnd,
		EventMessage,
		EventTurnEnd, EventRunEnd,
	}
	if len(kinds) != len(want) {
		t.Fatalf("事件序列长度不符: %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("第 %d 个事件应为 %s，实际 %s（全部: %v）", i, want[i], kinds[i], kinds)
		}
	}
}

func TestToolStreamEvents(t *testing.T) {
	var kinds []EventKind
	m := &scriptedModel{replies: []Completion{
		{ToolCalls: []ToolCall{call("a")}, Stop: FinishToolCalls},
		{Text: "ok", Stop: FinishStop},
	}}
	a := New(m, "sys", WithTools(echoTool{}), WithSubscriber(func(e Event) { kinds = append(kinds, e.Kind) }))
	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}

	var seq []EventKind
	for _, k := range kinds {
		if k == EventToolStart || k == EventToolDelta || k == EventToolEnd {
			seq = append(seq, k)
		}
	}
	want := []EventKind{EventToolStart, EventToolDelta, EventToolEnd}
	if len(seq) != len(want) {
		t.Fatalf("工具事件组数不符: %v", seq)
	}
	for i := range want {
		if seq[i] != want[i] {
			t.Fatalf("工具事件顺序应为 start/delta/end，实际 %v", seq)
		}
	}
}

func TestStreamEndCarriesFullContent(t *testing.T) {
	var ends []string
	a := New(reasoningModel{}, "sys", WithSubscriber(func(e Event) {
		if e.Kind == EventTextEnd || e.Kind == EventReasoningEnd {
			ends = append(ends, e.Delta)
		}
	}))
	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if len(ends) != 2 || ends[0] != "想一想" || ends[1] != "答" {
		t.Fatalf("end 事件应携带完整内容: %v", ends)
	}
}

// silentModel 不推送任何增量，只在 Completion 里给出完整内容。
type silentModel struct{}

func (silentModel) Generate(context.Context, Request) (Completion, error) {
	return Completion{Reasoning: "r", Text: "t", Stop: FinishStop}, nil
}

func TestNonStreamingCompletionStillEmitsStartAndEnd(t *testing.T) {
	var kinds []EventKind
	a := New(silentModel{}, "sys", WithSubscriber(func(e Event) { kinds = append(kinds, e.Kind) }))
	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	want := []EventKind{
		EventRunStart, EventMessage, EventTurnStart,
		EventReasoningStart, EventReasoningDelta, EventReasoningEnd,
		EventTextStart, EventTextDelta, EventTextEnd,
		EventMessage, EventTurnEnd, EventRunEnd,
	}
	if len(kinds) != len(want) {
		t.Fatalf("事件序列不符: %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("第 %d 个事件应为 %s，实际 %s", i, want[i], kinds[i])
		}
	}
}

// turn/start 与 turn/end 必须严格配对，覆盖三条退出路径：
// 纯文本收尾、模型报错、ctx 中止；订阅者据此界定计费/落盘单元，不能被吞。
func TestTurnStartEndAlwaysPaired(t *testing.T) {
	count := func(kinds []EventKind) (int, int) {
		var starts, ends int
		for _, k := range kinds {
			switch k {
			case EventTurnStart:
				starts++
			case EventTurnEnd:
				ends++
			}
		}
		return starts, ends
	}

	t.Run("纯文本回答", func(t *testing.T) {
		var kinds []EventKind
		a := New(silentModel{}, "sys", WithSubscriber(func(e Event) { kinds = append(kinds, e.Kind) }))
		if err := a.Run(context.Background(), "hi"); err != nil {
			t.Fatal(err)
		}
		s, e := count(kinds)
		if s != 1 || e != 1 {
			t.Fatalf("turn/start=%d turn/end=%d，应各为 1: %v", s, e, kinds)
		}
	})

	t.Run("模型报错", func(t *testing.T) {
		var kinds []EventKind
		a := New(&scriptedModel{err: errors.New("network down")}, "sys",
			WithSubscriber(func(e Event) { kinds = append(kinds, e.Kind) }))
		_ = a.Run(context.Background(), "hi")
		s, e := count(kinds)
		if s != 1 || e != 1 {
			t.Fatalf("turn/start=%d turn/end=%d，应各为 1: %v", s, e, kinds)
		}
	})

	t.Run("中止", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var kinds []EventKind
		m := &scriptedModel{replies: []Completion{
			{ToolCalls: []ToolCall{call("a")}, Stop: FinishToolCalls},
		}}
		a := New(m, "sys", WithTools(cancelOnExecute{cancel}),
			WithSubscriber(func(e Event) { kinds = append(kinds, e.Kind) }))
		_ = a.Run(ctx, "hi")
		s, e := count(kinds)
		if s != e || s == 0 {
			t.Fatalf("中止后 turn 事件仍须配对: start=%d end=%d: %v", s, e, kinds)
		}
	})
}
