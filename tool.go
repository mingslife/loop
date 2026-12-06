package loop

import (
	"context"
	"encoding/json"
)

// ToolSchema 是模型"被允许调用"的声明；Tool 是运行时"能执行"的实现。
type ToolSchema struct {
	Name        string
	Description string
	Parameters  map[string]any // JSON Schema
}

// Tool 只负责副作用本身。校验、权限、截断、错误归一化都在循环侧统一完成，
// 因此任何来源的工具（内置、MCP、嵌套 agent）天然共享同一条流水线。
type Tool interface {
	Schema() ToolSchema
	Execute(ctx context.Context, args json.RawMessage) (string, error)
}
