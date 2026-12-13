package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/neokn/goost/internal/core/component/conversation/application/usecase/sendprompt"
	"github.com/neokn/goost/internal/presentation/cli"
)

func enter(m *Model, text string) tea.Cmd {
	m.input.SetValue(text)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

// lastLine is the newest transcript line, as Plain prints it.
func lastLine(m *Model) string {
	lines := strings.Split(strings.TrimSpace(m.Plain()), "\n")
	return lines[len(lines)-1]
}

func TestModelAndEffortShowCurrentSettings(t *testing.T) {
	m := New(Deps{Model: "gemini-a", Effort: "medium"})

	if cmd := enter(m, "/model"); cmd != nil {
		t.Fatal("/model should not start the agent")
	}
	if p := m.Plain(); !strings.Contains(p, "model gemini-a") || !strings.Contains(p, "Usage: /model <model-name>") {
		t.Fatalf("/model output:\n%s", p)
	}
	enter(m, "/effort")
	if p := m.Plain(); !strings.Contains(p, "effort medium") || !strings.Contains(p, "minimal|low|medium|high") {
		t.Fatalf("/effort output:\n%s", p)
	}
	enter(m, "/status")
	if p := m.Plain(); !strings.Contains(p, "model gemini-a\neffort medium") {
		t.Fatalf("/status output:\n%s", p)
	}
	if bar := m.statusBar(); !strings.Contains(bar, "gemini-a") || !strings.Contains(bar, "effort medium") {
		t.Fatalf("status bar: %q", bar)
	}
	enter(m, "/help")
	if p := m.Plain(); !strings.Contains(p, "/model [name]") || !strings.Contains(p, "/effort [level]") {
		t.Fatalf("help misses the new commands:\n%s", p)
	}
}

func TestEffortDefaultsToHigh(t *testing.T) {
	m := New(Deps{Model: "gemini-a"})
	if m.settings.Effort != cli.DefaultEffort {
		t.Fatalf("effort = %q, want %q", m.settings.Effort, cli.DefaultEffort)
	}
}

func TestInvalidEffortChangesNothing(t *testing.T) {
	m := New(Deps{Model: "gemini-a", Effort: "high"})
	kept := &sendprompt.SendPrompt{}
	m.sendPrompt = kept

	enter(m, "/effort turbo")
	if got := lastLine(m); !strings.Contains(got, "minimal, low, medium, high") || !strings.Contains(got, "effort stays high") {
		t.Fatalf("error line: %q", got)
	}
	if m.settings.Effort != "high" || m.sendPrompt != kept {
		t.Fatalf("invalid effort changed state: effort %q, assistant dropped %v", m.settings.Effort, m.sendPrompt != kept)
	}
}

// /models is not /model with an argument.
func TestModelCommandNeedsExactName(t *testing.T) {
	m := New(Deps{Model: "gemini-a"})
	enter(m, "/models")
	if m.settings.Model != "gemini-a" || !strings.Contains(lastLine(m), "Unknown command") {
		t.Fatalf("/models was taken as /model: model %q, %q", m.settings.Model, lastLine(m))
	}
}

func TestSameSettingKeepsConversation(t *testing.T) {
	m := New(Deps{Model: "gemini-a", Effort: "low"})
	kept := &sendprompt.SendPrompt{}
	m.sendPrompt = kept
	enter(m, "/model gemini-a")
	enter(m, "/effort LOW")
	if m.sendPrompt != kept {
		t.Fatal("re-selecting the current setting dropped the conversation")
	}
	if !strings.Contains(lastLine(m), "nothing changed") {
		t.Fatalf("last line: %q", lastLine(m))
	}
}

// After a switch the next message rebuilds the assistant with the new
// settings, and the transcript says a new conversation context starts.
func TestSwitchRebuildsAssistantWithNewSettings(t *testing.T) {
	var calls []Settings
	m := New(Deps{
		Model:  "gemini-a",
		Effort: "high",
		NewSendPrompt: func(_ context.Context, s Settings) (*sendprompt.SendPrompt, error) {
			calls = append(calls, s)
			return &sendprompt.SendPrompt{}, nil
		},
	})
	if _, err := m.ensure(m.settings); err != nil {
		t.Fatal(err)
	}

	enter(m, "/model gemini-b")
	if !strings.Contains(lastLine(m), "Switched model to gemini-b") || !strings.Contains(m.Plain(), "new conversation context") {
		t.Fatalf("switch message:\n%s", m.Plain())
	}
	enter(m, "/effort Minimal")
	if !strings.Contains(lastLine(m), "Switched effort to minimal") {
		t.Fatalf("switch message: %q", lastLine(m))
	}
	if m.sendPrompt != nil {
		t.Fatal("switch kept the old assistant")
	}
	if _, err := m.ensure(m.settings); err != nil {
		t.Fatal(err)
	}

	want := []Settings{{"gemini-a", "high"}, {"gemini-b", "minimal"}}
	if len(calls) != len(want) || calls[0] != want[0] || calls[1] != want[1] {
		t.Fatalf("NewSendPrompt calls = %v, want %v", calls, want)
	}
	if bar := m.statusBar(); !strings.Contains(bar, "gemini-b") || !strings.Contains(bar, "effort minimal") {
		t.Fatalf("status bar not updated: %q", bar)
	}
}

// The chat goroutine builds the assistant with the settings taken when the
// message was sent.
func TestStartChatUsesCurrentSettings(t *testing.T) {
	got := make(chan Settings, 1)
	m := New(Deps{
		Model: "gemini-a",
		NewSendPrompt: func(_ context.Context, s Settings) (*sendprompt.SendPrompt, error) {
			got <- s
			return nil, context.Canceled
		},
	})
	enter(m, "/effort low")
	cmd := enter(m, "hi")
	if cmd == nil {
		t.Fatal("chat did not start")
	}
	runBatch(cmd)
	if s := <-got; s != (Settings{"gemini-a", "low"}) {
		t.Fatalf("assistant built with %v", s)
	}
}

// runBatch runs every command of a tea.Batch, the chat work included.
func runBatch(cmd tea.Cmd) {
	if batch, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range batch {
			if c != nil {
				c()
			}
		}
	}
}
