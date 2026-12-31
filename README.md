# Loop

[![GoDoc](https://pkg.go.dev/badge/github.com/mingslife/loop?status.svg)](https://pkg.go.dev/github.com/mingslife/loop?tab=doc)
[![MIT License](https://img.shields.io/badge/license-MIT-brightgreen.svg)](https://opensource.org/licenses/MIT)
[![codecov](https://codecov.io/github/mingslife/loop/graph/badge.svg?token=7k5PEUG4Mj)](https://codecov.io/github/mingslife/loop)

English | [中文](README.zh.md)

A minimal agent loop implementation. Inspired by [Pi](https://github.com/earendil-works/pi) and [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness).

For the design rationale, see [docs/agent-loop.md](docs/agent-loop.md).

## What it does

At its core, an agent is a loop: hand the conversation history to the model → the model returns text or tool calls → execute the tools and write the results back → hand it to the model again. `loop` provides this skeleton, and capabilities are assembled through interfaces and options:

| Assembly point | Role |
|---|---|
| `Model` | A single model call: `Generate(ctx, Request) (Completion, error)` |
| `Tool` | A tool: `Schema() ToolSchema` + `Execute(ctx, args)` |
| `Subscriber` | Consumes the `run/turn/text/reasoning/tool` event stream, for rendering, logging, or persistence |

## Core features

- **Messages are the single source of truth**: The append-only transcript is both the runtime state and the only source of model context; `Transcript()` returns a shallow copy — callers must not mutate it.
- **The turn is the scheduling unit**: `FinishStop` ends the current run; `FinishToolCalls` executes the tools and then continues; on `FinishLength`, the entire batch of tools is settled with error results and the model is asked to retry.
- **Failures normalize into messages**: Model call failures, tool errors, and tool panics all become messages in the transcript, consumed by the upper layer as data.
- **Calls and results are strictly paired**: Each `ToolCall` corresponds to exactly one tool message, and on abort they are settled one by one as well.
- **Reasoning and output are separated**: `reasoning` and `text` are two parallel channels, both streamed and both preserved in the transcript.
- **Tool output enters the context verbatim**: Whatever `Execute` returns is exactly what the tool message contains; policies such as trimming and truncation are handled by the tool implementation itself.

## Installation

```bash
go get -u github.com/mingslife/loop
```

## Usage

```go
a := loop.New(model, []loop.Message{
	{Role: loop.RoleSystem, Text: systemPrompt}, // initial messages, e.g. the system prompt
},
	loop.WithTools(myTool{}), // register callable tools
	loop.WithSubscriber(render), // subscribe to the event stream
)

if err := a.Run(ctx, "Have a look at the current directory"); err != nil {
	// An error only means the invocation is malformed (e.g. empty input);
	// runtime failures have already become messages.
}

for _, m := range a.Transcript() { // shallow copy of the history; do not mutate
	_ = m
}
```

Implementing a tool:

```go
type Clock struct{}

func (Clock) Schema() loop.ToolSchema {
	return loop.ToolSchema{
		Name:        "now",
		Description: "Returns the current time", // no parameters; leave Parameters empty
	}
}

func (Clock) Execute(ctx context.Context, _ json.RawMessage) (string, error) {
	return time.Now().Format(time.RFC3339), nil
}
```

When implementing `Model`, translate messages into the target interface's payload (translating the `Parameters` declaration list into the provider's JSON Schema), emit streaming increments through the `OnText` / `OnReasoning` callbacks, and finally return the aggregated `Completion`.

## Event stream

Within a run, events are emitted in a fixed order, and the three content types share the same `start → delta → end` shape:

```
run/start
  message(user)
  turn/start
    reasoning/start → reasoning/delta… → reasoning/end
    text/start      → text/delta…      → text/end
    message(assistant)
    tool/start      → tool/delta        → tool/end → message(tool)
  turn/end
run/end
```

The `end` event carries the complete content of that segment; when an adapter only fills in `Completion`, the core emits `start → delta(full text) → end` on its behalf, keeping the event shape stable.

## License

[MIT](LICENSE)
