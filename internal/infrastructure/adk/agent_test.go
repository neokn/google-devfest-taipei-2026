package adk

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/neokn/goost/internal/core/component/conversation/application/usecase/sendprompt"
	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
)

func TestSendBasicChat(t *testing.T) {
	var gotThinking genai.ThinkingLevel
	llm := &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(req *model.LLMRequest) (*model.LLMResponse, error) {
			if req.Config != nil && req.Config.ThinkingConfig != nil {
				gotThinking = req.Config.ThinkingConfig.ThinkingLevel
			}
			return adktest.TextResponse("Hello from goost!"), nil
		},
	}}

	ad, err := New(context.Background(), llm, Options{})
	if err != nil {
		t.Fatal(err)
	}

	var got strings.Builder
	err = ad.Send(context.Background(), "hi", func(ev assistant.Event) error {
		if !ev.Partial {
			got.WriteString(ev.Text)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.String(), "Hello from goost!") {
		t.Fatalf("unexpected reply: %q", got.String())
	}
	if gotThinking != genai.ThinkingLevelHigh {
		t.Fatalf("thinking level = %q, want %q", gotThinking, genai.ThinkingLevelHigh)
	}
	if ad.ModelName() != "scripted-llm" {
		t.Fatalf("model = %s", ad.ModelName())
	}
}

func TestSendStopsOnYieldError(t *testing.T) {
	ad, err := New(context.Background(), &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(*model.LLMRequest) (*model.LLMResponse, error) { return adktest.TextResponse("hi"), nil },
	}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("yield failed")
	if err := ad.Send(context.Background(), "hi", func(assistant.Event) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
}

type echoArgs struct {
	Msg string `json:"msg"`
}

type echoResult struct {
	Echo string `json:"echo"`
}

// TestSendTranslatesToolRoundTrip drives a real ADK function tool through Send and checks
// the Core sees call, result and final reply as vendor-free events, in order.
func TestSendTranslatesToolRoundTrip(t *testing.T) {
	echo, err := functiontool.New(functiontool.Config{
		Name:        "echo",
		Description: "Echo the message back.",
	}, func(_ adkagent.Context, args echoArgs) (echoResult, error) {
		return echoResult{Echo: args.Msg}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	llm := &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(*model.LLMRequest) (*model.LLMResponse, error) {
			return adktest.ToolCallResponse("c1", "echo", map[string]any{"msg": "hi"}), nil
		},
		func(*model.LLMRequest) (*model.LLMResponse, error) { return adktest.TextResponse("all done"), nil },
	}}
	ad, err := New(context.Background(), llm, Options{Tools: []tool.Tool{echo}})
	if err != nil {
		t.Fatal(err)
	}

	var events []assistant.Event
	err = ad.Send(context.Background(), "say hi", func(ev assistant.Event) error {
		events = append(events, ev)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var callAt, resultAt, finalAt = -1, -1, -1
	for i, ev := range events {
		switch {
		case len(ev.ToolCalls) > 0:
			callAt = i
			want := []assistant.ToolCall{{Name: "echo", Args: map[string]any{"msg": "hi"}}}
			if !reflect.DeepEqual(ev.ToolCalls, want) {
				t.Fatalf("tool calls = %#v, want %#v", ev.ToolCalls, want)
			}
		case len(ev.ToolResults) > 0:
			resultAt = i
			if len(ev.ToolResults) != 1 || ev.ToolResults[0].Name != "echo" {
				t.Fatalf("tool results = %#v", ev.ToolResults)
			}
			if got := ev.ToolResults[0].Response["echo"]; got != "hi" {
				t.Fatalf("tool response = %#v, want echo=hi", ev.ToolResults[0].Response)
			}
		case !ev.Partial && ev.Text == "all done":
			finalAt = i
		}
	}
	if callAt < 0 || resultAt < 0 || finalAt < 0 || !(callAt < resultAt && resultAt < finalAt) {
		t.Fatalf("want call < result < final, got %d, %d, %d in %#v", callAt, resultAt, finalAt, events)
	}
}

// TestSendThroughSendPromptUseCase wires the adapter behind the Core use case, as main does.
func TestSendThroughSendPromptUseCase(t *testing.T) {
	calls := 0
	llm := &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(*model.LLMRequest) (*model.LLMResponse, error) {
			calls++
			return adktest.TextResponse("Hello from the use case"), nil
		},
	}}
	ad, err := New(context.Background(), llm, Options{})
	if err != nil {
		t.Fatal(err)
	}
	uc := sendprompt.New(ad)

	if err := uc.Handle(context.Background(), sendprompt.Command{Prompt: "  "}, nil); err == nil {
		t.Fatal("blank prompt must be rejected")
	}
	if calls != 0 {
		t.Fatalf("model called %d times for a blank prompt, want 0", calls)
	}

	var final *sendprompt.Event
	err = uc.Handle(context.Background(), sendprompt.Command{Prompt: "hi"}, func(ev sendprompt.Event) error {
		if !ev.Partial && ev.Text != "" {
			final = &ev
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if final == nil || final.Text != "Hello from the use case" {
		t.Fatalf("final event = %#v", final)
	}
	if calls != 1 {
		t.Fatalf("model called %d times, want 1", calls)
	}
}

func adkEvent(partial bool, parts ...*genai.Part) *session.Event {
	return &session.Event{LLMResponse: model.LLMResponse{
		Partial: partial,
		Content: &genai.Content{Role: genai.RoleModel, Parts: parts},
	}}
}

func TestToEvent(t *testing.T) {
	text := func(s string) *genai.Part { return &genai.Part{Text: s} }
	call := func(name string, args map[string]any) *genai.Part {
		return &genai.Part{FunctionCall: &genai.FunctionCall{ID: "id", Name: name, Args: args}}
	}
	resp := func(name string, r map[string]any) *genai.Part {
		return &genai.Part{FunctionResponse: &genai.FunctionResponse{ID: "id", Name: name, Response: r}}
	}

	tests := []struct {
		name   string
		in     *session.Event
		want   assistant.Event
		wantOK bool
	}{
		{name: "nil event", in: nil},
		{name: "nil content", in: &session.Event{}},
		{
			name:   "partial text keeps the Partial flag",
			in:     adkEvent(true, text("Hel")),
			want:   assistant.Event{Partial: true, Text: "Hel"},
			wantOK: true,
		},
		{
			name:   "finished text",
			in:     adkEvent(false, text("Hello")),
			want:   assistant.Event{Text: "Hello"},
			wantOK: true,
		},
		{
			name:   "text parts are concatenated",
			in:     adkEvent(false, text("Hel"), text("lo")),
			want:   assistant.Event{Text: "Hello"},
			wantOK: true,
		},
		{
			name:   "thought parts are skipped",
			in:     adkEvent(false, &genai.Part{Text: "thinking...", Thought: true}, text("answer")),
			want:   assistant.Event{Text: "answer"},
			wantOK: true,
		},
		{
			name: "thought function call is skipped",
			in: adkEvent(false, &genai.Part{
				Thought:      true,
				FunctionCall: &genai.FunctionCall{Name: "read_file"},
			}),
			want:   assistant.Event{},
			wantOK: true,
		},
		{
			name:   "nil part is skipped",
			in:     adkEvent(false, nil, text("ok")),
			want:   assistant.Event{Text: "ok"},
			wantOK: true,
		},
		{
			name: "tool confirmation call and response are filtered",
			in: adkEvent(false,
				call(toolconfirmation.FunctionCallName, map[string]any{"x": 1}),
				resp(toolconfirmation.FunctionCallName, map[string]any{"y": 2}),
			),
			want:   assistant.Event{},
			wantOK: true,
		},
		{
			name: "nameless call and response are filtered",
			in: adkEvent(false,
				call("", map[string]any{"x": 1}),
				resp("", map[string]any{"y": 2}),
			),
			want:   assistant.Event{},
			wantOK: true,
		},
		{
			name: "function call becomes ToolCall",
			in:   adkEvent(false, call("read_file", map[string]any{"path": "notes.txt"})),
			want: assistant.Event{ToolCalls: []assistant.ToolCall{
				{Name: "read_file", Args: map[string]any{"path": "notes.txt"}},
			}},
			wantOK: true,
		},
		{
			name: "function response becomes ToolResult",
			in:   adkEvent(false, resp("read_file", map[string]any{"ok": true, "text": "hello"})),
			want: assistant.Event{ToolResults: []assistant.ToolResult{
				{Name: "read_file", Response: map[string]any{"ok": true, "text": "hello"}},
			}},
			wantOK: true,
		},
		{
			name: "text, call and response mix, confirmation filtered out",
			in: adkEvent(false,
				text("working"),
				call("list_files", nil),
				call(toolconfirmation.FunctionCallName, nil),
				resp("list_files", map[string]any{"files": []string{"a"}}),
			),
			want: assistant.Event{
				Text:      "working",
				ToolCalls: []assistant.ToolCall{{Name: "list_files"}},
				ToolResults: []assistant.ToolResult{
					{Name: "list_files", Response: map[string]any{"files": []string{"a"}}},
				},
			},
			wantOK: true,
		},
		{
			// A non-partial event with nothing left still ends a streamed reply downstream.
			name:   "only thought parts still yields an empty event",
			in:     adkEvent(false, &genai.Part{Text: "hmm", Thought: true}),
			want:   assistant.Event{},
			wantOK: true,
		},
		{
			name:   "empty partial keeps the Partial flag",
			in:     adkEvent(true),
			want:   assistant.Event{Partial: true},
			wantOK: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := toEvent(tt.in)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("event = %#v\nwant    %#v", got, tt.want)
			}
		})
	}
}
