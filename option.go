package loop

// Option 在 New 时定制 Agent；不传任何 Option 即得到全部默认行为。
type Option func(*Agent)

// WithTools 注册本次 Agent 可调用的工具；同名工具以后注册的为准，位置保持首次注册序。
func WithTools(tools ...Tool) Option {
	return func(a *Agent) {
		for _, t := range tools {
			name := t.Schema().Name
			if _, exists := a.tools[name]; !exists {
				a.toolNames = append(a.toolNames, name)
			}
			a.tools[name] = t
		}
	}
}

// WithMaxTurns 限制一次 Run 内的最大轮数（一次模型调用及其工具执行为一轮）。
// n <= 0 表示不限（默认）；达到上限时追加一条 ErrMaxTurns 错误消息并正常收尾，
// Run 不返回 error，事件序列完整。预算、熔断类策略由上层基于事件流自行实现。
func WithMaxTurns(n int) Option {
	return func(a *Agent) {
		if n > 0 {
			a.maxTurns = n
		}
	}
}

// WithSubscriber 订阅事件流；不设置时事件被丢弃。
func WithSubscriber(h func(Event)) Option {
	return func(a *Agent) {
		if h != nil {
			a.subscriber = h
		}
	}
}
