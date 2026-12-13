// Package adk is the outbound adapter that implements the assistant port on top of the
// Google ADK: one llmagent, runner and in-memory session, with ADK session events
// translated into vendor-free assistant events.
package adk

import (
	"context"
	"fmt"
	"strings"

	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/neokn/goost/internal/core/port/assistant"
)

// AppName is the ADK application name stored on sessions.
const AppName = "goost"

const defaultInstruction = `You are goost, a helpful coding assistant running inside the terminal.
Be concise, clear, and accurate.`

// Instruction is the root agent's instruction in the real app: goost holds every
// tool itself and says what each one may touch.
const Instruction = `You are goost, a coding assistant running inside the terminal.
File tools (list_files, read_file, write_file, edit_file) work only inside the workspace.
run_shell may read outside it, except home dot directories such as ~/.ssh, but writes only to the workspace and temp directories.
Git-ignored .env files are off limits to every tool, and .mcp.json is read-only.
google_search and url_context, when available, look things up on the web.
When MCP tools are available, use them to look up information or act on the external systems they cover. When skills are available, load a relevant one (load_skill and its related tools) for reference procedures.
Call local tools, MCP tools, or skills as needed, and report verified results concisely.`

// Options configures optional capabilities on the ADK agent.
type Options struct {
	Instruction   string
	ThinkingLevel genai.ThinkingLevel
	Tools         []tool.Tool
	Toolsets      []tool.Toolset
}

// Assistant is a long-lived ADK runner around one LLM agent.
type Assistant struct {
	modelName string
	runner    *runner.Runner
	userID    string
	sessionID string
}

var _ assistant.Assistant = (*Assistant)(nil)

// NewRootAgent builds goost's root llmagent, named "goost", from llm and opts.
// The TUI and -p wrap it in an Assistant; the web UI hands it to the ADK
// launcher, which owns its own runner and sessions.
func NewRootAgent(llm model.LLM, opts Options) (adkagent.Agent, error) {
	if llm == nil {
		return nil, fmt.Errorf("model is required")
	}
	instruction := opts.Instruction
	if instruction == "" {
		instruction = defaultInstruction
	}
	thinkingLevel := opts.ThinkingLevel
	if thinkingLevel == "" {
		thinkingLevel = genai.ThinkingLevelHigh
	}

	ag, err := llmagent.New(llmagent.Config{
		Name:        "goost",
		Description: "Terminal coding assistant powered by Google ADK Go.",
		Model:       llm,
		Instruction: instruction,
		GenerateContentConfig: &genai.GenerateContentConfig{
			ThinkingConfig: &genai.ThinkingConfig{
				ThinkingLevel: thinkingLevel,
			},
		},
		Tools:    opts.Tools,
		Toolsets: opts.Toolsets,
	})
	if err != nil {
		return nil, fmt.Errorf("create agent: %w", err)
	}
	return ag, nil
}

// New builds the root agent (see NewRootAgent) behind an in-memory session and runner.
func New(ctx context.Context, llm model.LLM, opts Options) (*Assistant, error) {
	ag, err := NewRootAgent(llm, opts)
	if err != nil {
		return nil, err
	}

	sessions := session.InMemoryService()
	const userID = "local"
	created, err := sessions.Create(ctx, &session.CreateRequest{
		AppName: AppName,
		UserID:  userID,
	})
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}

	r, err := runner.New(runner.Config{
		AppName:        AppName,
		Agent:          ag,
		SessionService: sessions,
	})
	if err != nil {
		return nil, fmt.Errorf("create runner: %w", err)
	}

	return &Assistant{
		modelName: llm.Name(),
		runner:    r,
		userID:    userID,
		sessionID: created.Session.ID(),
	}, nil
}

// ModelName returns the name reported by the underlying model.
func (a *Assistant) ModelName() string { return a.modelName }

// Send sends one user message and streams the turn to yield as vendor-free assistant events.
func (a *Assistant) Send(ctx context.Context, prompt string, yield func(assistant.Event) error) error {
	msg := genai.NewContentFromText(prompt, genai.RoleUser)
	runCfg := adkagent.RunConfig{
		StreamingMode: adkagent.StreamingModeSSE,
	}
	for ev, err := range a.runner.Run(ctx, a.userID, a.sessionID, msg, runCfg) {
		if err != nil {
			return err
		}
		out, ok := toEvent(ev)
		if !ok {
			continue
		}
		if yield != nil {
			if err := yield(out); err != nil {
				return err
			}
		}
	}
	return nil
}

// toEvent translates one ADK session event into the Core's event. It reports false for
// events without content. An event whose parts are all skipped is still returned, empty:
// a non-partial one is what ends a streamed reply downstream.
func toEvent(ev *session.Event) (assistant.Event, bool) {
	if ev == nil || ev.Content == nil {
		return assistant.Event{}, false
	}
	out := assistant.Event{Author: ev.Author, Partial: ev.Partial}
	var text strings.Builder
	for _, part := range ev.Content.Parts {
		if part == nil || part.Thought {
			continue
		}
		text.WriteString(part.Text)
		if c := part.FunctionCall; c != nil && c.Name != "" && c.Name != toolconfirmation.FunctionCallName {
			out.ToolCalls = append(out.ToolCalls, assistant.ToolCall{Name: c.Name, Args: c.Args})
		}
		if r := part.FunctionResponse; r != nil && r.Name != "" && r.Name != toolconfirmation.FunctionCallName {
			out.ToolResults = append(out.ToolResults, assistant.ToolResult{Name: r.Name, Response: r.Response})
		}
	}
	out.Text = text.String()
	return out, true
}
