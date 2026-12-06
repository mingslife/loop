// Package loop 是与 provider 无关的智能体运行时：
// 消息是唯一真相，循环只做调度，失败是数据而非异常。
package loop

import "encoding/json"

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// FinishReason 决定循环的去留，而不是由调用方猜测。
type FinishReason string

const (
	FinishStop      FinishReason = "stop"       // 模型自然收尾，循环停止
	FinishToolCalls FinishReason = "tool_calls" // 模型请求工具，循环继续
	FinishLength    FinishReason = "length"     // 输出被截断，参数不可信
	FinishError     FinishReason = "error"
	FinishAborted   FinishReason = "aborted"
)

// ToolCall 是模型的"意图"，尚未发生任何副作用。
type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

// Message 是应用层消息：既是 transcript 的条目，也是事件流的载荷。
// 各角色只使用自己相关的字段，投影到 provider 时由适配层翻译。
type Message struct {
	Role Role
	Text string

	Reasoning string // 仅 assistant：模型思考内容，保留但不回传给 provider

	ToolCalls []ToolCall   // 仅 assistant
	Stop      FinishReason // 仅 assistant

	ToolCallID string // 仅 tool：每个 ToolCall 必有一条对应结果
	IsError    bool   // 仅 tool
}
