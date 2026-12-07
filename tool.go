package loop

import (
	"context"
	"encoding/json"
)

// ToolSchema 是模型"被允许调用"的声明；Tool 是运行时"能执行"的实现。
type ToolSchema struct {
	Name        string
	Description string
	Parameters  []*ToolParameter // 按声明序，由适配层翻译为 provider 的 JSON Schema
}

// ToolParameterType 是参数的 JSON Schema 类型。
type ToolParameterType string

const (
	ToolParameterString  ToolParameterType = "string"
	ToolParameterNumber  ToolParameterType = "number"
	ToolParameterInteger ToolParameterType = "integer"
	ToolParameterBoolean ToolParameterType = "boolean"
	ToolParameterObject  ToolParameterType = "object"
	ToolParameterArray   ToolParameterType = "array"
)

// ToolParameter 声明单个工具参数。
type ToolParameter struct {
	Name        string
	Type        ToolParameterType
	Description string
	Required    bool

	Properties []*ToolParameter // 仅 object：子字段，按声明序
	Items      *ToolParameter   // 仅 array：元素类型，Name 留空
	Enum       []string         // 仅 string：允许的取值
}

// Tool 只负责副作用本身。校验、权限、截断、错误归一化都在循环侧统一完成，
// 因此任何来源的工具（内置、MCP、嵌套 agent）天然共享同一条流水线。
type Tool interface {
	Schema() ToolSchema
	Execute(ctx context.Context, args json.RawMessage) (string, error)
}
