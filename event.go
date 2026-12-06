package loop

type EventKind string

const (
	EventRunStart  EventKind = "run/start"
	EventTurnStart EventKind = "turn/start"

	// 思考内容：一个 assistant 回合内最多一段。
	EventReasoningStart EventKind = "reasoning/start"
	EventReasoningDelta EventKind = "reasoning/delta"
	EventReasoningEnd   EventKind = "reasoning/end"

	// 输出文本：一个 assistant 回合内最多一段。
	EventTextStart EventKind = "text/start"
	EventTextDelta EventKind = "text/delta"
	EventTextEnd   EventKind = "text/end"

	// 工具调用：每个 ToolCall 各有一组，delta 携带工具输出的内容。
	EventToolStart EventKind = "tool/start"
	EventToolDelta EventKind = "tool/delta"
	EventToolEnd   EventKind = "tool/end"

	EventMessage EventKind = "message" // 每条消息落定（含错误消息）
	EventTurnEnd EventKind = "turn/end"
	EventRunEnd  EventKind = "run/end"
)

// Event 是有序事实流；UI / 日志 / 持久化都只是它的投影，不拥有状态。
// Delta 在 delta 事件中是增量片段，在 end 事件中是该段完整内容。
type Event struct {
	Kind    EventKind
	Message *Message
	Call    *ToolCall
	Delta   string
}
