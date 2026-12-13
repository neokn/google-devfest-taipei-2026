package sendprompt

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/neokn/goost/internal/core/port/assistant"
)

// fakeAssistant replays events and records how it was called.
type fakeAssistant struct {
	events  []assistant.Event
	err     error
	calls   int
	prompts []string
}

func (f *fakeAssistant) Send(_ context.Context, prompt string, yield func(assistant.Event) error) error {
	f.calls++
	f.prompts = append(f.prompts, prompt)
	for _, ev := range f.events {
		if err := yield(ev); err != nil {
			return err
		}
	}
	return f.err
}

func TestHandleRejectsEmptyPromptWithoutCallingAssistant(t *testing.T) {
	for _, prompt := range []string{"", "   ", "\n\t "} {
		fake := &fakeAssistant{}
		err := New(fake).Handle(context.Background(), Command{Prompt: prompt}, func(Event) error {
			t.Fatalf("yield called for prompt %q", prompt)
			return nil
		})
		if err == nil || err.Error() != "prompt is required" {
			t.Fatalf("prompt %q: err = %v, want %q", prompt, err, "prompt is required")
		}
		if fake.calls != 0 {
			t.Fatalf("prompt %q: assistant called %d times, want 0", prompt, fake.calls)
		}
	}
}

func TestHandleForwardsTrimmedPromptAndEventsInOrder(t *testing.T) {
	want := []Event{
		{Partial: true, Text: "Hel"},
		{Partial: true, Text: "lo"},
		{ToolCalls: []ToolCall{{Name: "read_file", Args: map[string]any{"path": "a.txt"}}}},
		{ToolResults: []ToolResult{{Name: "read_file", Response: map[string]any{"ok": true}}}},
		{Text: "Hello"},
	}
	fake := &fakeAssistant{events: want}

	var got []Event
	err := New(fake).Handle(context.Background(), Command{Prompt: "  hi there \n"}, func(ev Event) error {
		got = append(got, ev)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fake.prompts, []string{"hi there"}) {
		t.Fatalf("prompts = %q, want [\"hi there\"]", fake.prompts)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %#v\nwant     %#v", got, want)
	}
}

func TestHandlePropagatesYieldError(t *testing.T) {
	boom := errors.New("yield failed")
	fake := &fakeAssistant{events: []assistant.Event{{Text: "a"}, {Text: "b"}}}

	seen := 0
	err := New(fake).Handle(context.Background(), Command{Prompt: "hi"}, func(Event) error {
		seen++
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	if seen != 1 {
		t.Fatalf("yield called %d times after returning an error, want 1", seen)
	}
}

func TestHandlePropagatesAssistantError(t *testing.T) {
	boom := errors.New("model down")
	fake := &fakeAssistant{events: []assistant.Event{{Text: "partial work"}}, err: boom}

	var got []Event
	err := New(fake).Handle(context.Background(), Command{Prompt: "hi"}, func(ev Event) error {
		got = append(got, ev)
		return nil
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	if len(got) != 1 || got[0].Text != "partial work" {
		t.Fatalf("events before error = %#v", got)
	}
}
