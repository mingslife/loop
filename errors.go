package loop

import "errors"

// 本包对外暴露的错误只描述失败类别；需要补充上下文时用 fmt.Errorf 的 %w 包装，
// 调用方依然可以用 errors.Is 判定到具体哨兵错误。
var (
	// ErrEmptyInput 表示 Run 收到空输入，属于调用方式错误。
	ErrEmptyInput = errors.New("empty input")

	// ErrTruncatedToolArgs 表示模型输出因长度上限截断，本批参数不可信。
	ErrTruncatedToolArgs = errors.New("tool arguments unavailable: model output was truncated, retry the call")

	// ErrAborted 表示上下文已取消，操作未开始或未完成。
	ErrAborted = errors.New("operation aborted")

	// ErrUnknownTool 表示请求调用的工具未注册。
	ErrUnknownTool = errors.New("unknown tool")

	// ErrInvalidToolArgs 表示工具参数不是合法 JSON。
	ErrInvalidToolArgs = errors.New("tool arguments are not valid JSON")

	// ErrToolPanic 表示工具执行过程中发生 panic，已被归一化为错误结果。
	ErrToolPanic = errors.New("tool panicked")

	// ErrMaxTurns 表示本次 run 达到 WithMaxTurns 设定的轮数上限，已作为错误消息落定。
	ErrMaxTurns = errors.New("max turns reached")
)
