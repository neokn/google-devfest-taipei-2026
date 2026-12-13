// Package assistant is the outbound port through which the Core talks to an LLM agent
// runtime. It uses only the standard library, so the Core never sees vendor types.
package assistant

import "context"

// ToolCall is one function call the model asked for.
type ToolCall struct {
	Name string
	Args map[string]any
}

// ToolResult is one function response fed back to the model.
type ToolResult struct {
	Name     string
	Response map[string]any
}

// Event is one step of an assistant turn, already stripped of vendor detail.
type Event struct {
	// Author names the agent that produced the event; empty or "goost" is the
	// main agent, anything else another agent.
	Author string
	// Partial reports that Text is a streamed fragment of the reply.
	Partial bool
	// Text is the reply text: a fragment when Partial, the full text otherwise.
	Text        string
	ToolCalls   []ToolCall
	ToolResults []ToolResult
}

// Assistant is what the Core needs from an LLM agent runtime.
type Assistant interface {
	// Send delivers one user prompt and calls yield for each Event of the turn, in order.
	// If yield returns an error, Send stops and returns it.
	Send(ctx context.Context, prompt string, yield func(Event) error) error
}
