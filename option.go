package loop

// Option 在 New 时定制 Agent；不传任何 Option 即得到全部默认行为。
type Option func(*Agent)

// WithTools 注册本次 Agent 可调用的工具；同名工具以后注册的为准。
func WithTools(tools ...Tool) Option {
	return func(a *Agent) {
		for _, t := range tools {
			a.tools[t.Schema().Name] = t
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
