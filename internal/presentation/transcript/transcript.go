// Package transcript turns assistant events into chat lines.
// Partials are appended; the finished event replaces that line instead of repeating it.
package transcript

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/neokn/goost/internal/core/component/conversation/application/usecase/sendprompt"
)

// Kind classifies a transcript line.
type Kind int

const (
	KindUser Kind = iota
	KindAssistant
	KindToolCall
	KindToolResult
	KindSystem
	KindError
	KindDiff
)

// Line is one rendered block in the chat.
type Line struct {
	Kind  Kind
	Title string
	Body  string
}

// Output is what a consumer should print for one event.
type Output struct {
	// Stream is partial assistant text to write without a trailing newline.
	Stream string
	// StreamBreak ends a streamed assistant line.
	StreamBreak bool
	// Lines are complete blocks (tool calls, results, a non-streamed reply).
	Lines []Line
}

// Buffer is the scrollback for one session.
type Buffer struct {
	Lines []Line

	streaming   bool
	streamIndex int
	streamed    string
}

// Add appends a local line (user text, system notes, diffs).
func (b *Buffer) Add(kind Kind, title, body string) {
	b.streaming = false
	b.Lines = append(b.Lines, Line{Kind: kind, Title: title, Body: body})
}

// Apply folds one assistant event into the buffer and reports what to print.
// A non-partial event ends an active stream even when it carries nothing.
func (b *Buffer) Apply(ev sendprompt.Event) Output {
	text := ev.Text
	var out Output

	title := ev.Author
	if title == "goost" {
		title = ""
	}
	if ev.Partial {
		if text != "" {
			out.Stream = text
			if !b.streaming && title != "" {
				out.Stream = title + "  " + text // another agent starts speaking
			}
			b.appendStream(title, text)
		}
		return out
	}

	if b.streaming {
		if text != "" {
			b.Lines[b.streamIndex].Body = text
		}
		b.streaming = false
		b.streamed = ""
		out.StreamBreak = true
	} else if text != "" {
		line := Line{Kind: KindAssistant, Title: title, Body: text}
		b.Lines = append(b.Lines, line)
		out.Lines = append(out.Lines, line)
	}

	for _, call := range ev.ToolCalls {
		line := Line{Kind: KindToolCall, Title: call.Name, Body: formatArgs(call.Args)}
		b.Lines = append(b.Lines, line)
		out.Lines = append(out.Lines, line)
	}
	for _, resp := range ev.ToolResults {
		line := Line{Kind: KindToolResult, Title: resp.Name, Body: formatMap(resp.Response)}
		b.Lines = append(b.Lines, line)
		out.Lines = append(out.Lines, line)
	}
	return out
}

// LastAssistant returns the latest assistant body.
func (b *Buffer) LastAssistant() string {
	for i := len(b.Lines) - 1; i >= 0; i-- {
		if b.Lines[i].Kind == KindAssistant && strings.TrimSpace(b.Lines[i].Body) != "" {
			return b.Lines[i].Body
		}
	}
	return ""
}

func (b *Buffer) appendStream(title, delta string) {
	if !b.streaming {
		b.Lines = append(b.Lines, Line{Kind: KindAssistant, Title: title, Body: delta})
		b.streamIndex = len(b.Lines) - 1
		b.streaming = true
		b.streamed = delta
		return
	}
	b.streamed += delta
	b.Lines[b.streamIndex].Body = b.streamed
}

func formatArgs(args map[string]any) string {
	if len(args) == 0 {
		return "{}"
	}
	return formatMap(args)
}

func formatMap(v map[string]any) string {
	if v == nil {
		return ""
	}
	// Drop bulky diffs from the tool-result card; the approval view shows them.
	copied := make(map[string]any, len(v))
	for k, val := range v {
		if k == "diff" {
			if s, ok := val.(string); ok && len(s) > 0 {
				copied[k] = fmt.Sprintf("(%d bytes)", len(s))
				continue
			}
		}
		if s, ok := val.(string); ok && len(s) > 1500 {
			copied[k] = s[:1500] + "…"
			continue
		}
		copied[k] = val
	}
	body, err := json.MarshalIndent(copied, "", "  ")
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(body)
}

// Write prints Output to w. Stream chunks are not line-buffered.
func Write(w io.Writer, out Output) {
	if out.Stream != "" {
		fmt.Fprint(w, out.Stream)
	}
	if out.StreamBreak {
		fmt.Fprintln(w)
	}
	for _, line := range out.Lines {
		fmt.Fprintln(w, FormatLine(line))
	}
}

// Label is the head text of a block: the role marker or tool name that
// introduces its body. It is the single place that knows what each Kind is
// called, so every renderer shows the same words and only decides styling and
// layout. KindSystem (and any unknown Kind) has no fixed label and uses Title,
// which may be empty.
func Label(line Line) string {
	switch line.Kind {
	case KindUser:
		return "you"
	case KindAssistant:
		if line.Title != "" {
			return line.Title // another agent
		}
		return "goost"
	case KindToolCall:
		return "→ " + line.Title
	case KindToolResult:
		return "← " + line.Title
	case KindDiff:
		if line.Title != "" {
			return "diff " + line.Title
		}
		return "diff"
	case KindError:
		return "error"
	default:
		return line.Title
	}
}

// FormatLine renders one block as plain text.
func FormatLine(line Line) string {
	head := Label(line)
	switch line.Kind {
	case KindToolCall, KindToolResult:
		return head + "\n" + indent(line.Body)
	case KindDiff:
		return head + "\n" + line.Body
	default:
		if head == "" {
			return line.Body
		}
		return head + "  " + line.Body
	}
}

func indent(s string) string {
	if s == "" {
		return "  "
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = "  " + line
	}
	return strings.Join(lines, "\n")
}
