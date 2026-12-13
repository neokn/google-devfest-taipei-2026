// Package sendprompt is the use case that sends one user prompt to the assistant and
// streams the resulting events back to the caller.
package sendprompt

import (
	"context"
	"errors"
	"strings"

	"github.com/neokn/goost/internal/core/port/assistant"
)

// Event, ToolCall and ToolResult are aliases of the port types, so Presentation imports
// only this use case.
type (
	Event      = assistant.Event
	ToolCall   = assistant.ToolCall
	ToolResult = assistant.ToolResult
)

// Command is the input of the use case.
type Command struct {
	Prompt string
}

// SendPrompt sends a prompt to the assistant.
type SendPrompt struct {
	assistant assistant.Assistant
}

// New builds the use case over an assistant port.
func New(a assistant.Assistant) *SendPrompt {
	return &SendPrompt{assistant: a}
}

// Handle trims and validates the prompt, then streams the assistant's events to yield.
func (s *SendPrompt) Handle(ctx context.Context, cmd Command, yield func(Event) error) error {
	prompt := strings.TrimSpace(cmd.Prompt)
	if prompt == "" {
		return errors.New("prompt is required")
	}
	return s.assistant.Send(ctx, prompt, yield)
}
