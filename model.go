package loop

import "context"

// Request 是一次模型调用的完整载荷，不携带任何隐藏状态。
type Request struct {
	Messages []Message
	Tools    []ToolSchema

	// 可选的流式观察点，不影响结果。
	OnText      func(delta string) // 输出内容增量
	OnReasoning func(delta string) // 思考内容增量
}

// Completion 是一次模型调用的结果：思考、文本、工具意图与停止原因。
type Completion struct {
	Reasoning string
	Text      string
	ToolCalls []ToolCall
	Stop      FinishReason
}

// Model 把 provider 差异隔离在实现里：换 provider 只需换这一个接口。
type Model interface {
	Generate(ctx context.Context, req Request) (Completion, error)
}
