package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/neokn/goost/internal/core/component/conversation/application/usecase/sendprompt"
	"github.com/neokn/goost/internal/presentation/transcript"
)

// RunPrompt runs one prompt non-interactively through uc, streams the transcript to
// stdout, writes any error to stderr, and returns the process exit code.
func RunPrompt(ctx context.Context, uc *sendprompt.SendPrompt, prompt string, stdout, stderr io.Writer) int {
	var buf transcript.Buffer
	err := uc.Handle(ctx, sendprompt.Command{Prompt: prompt}, func(ev sendprompt.Event) error {
		transcript.Write(stdout, buf.Apply(ev))
		return nil
	})
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	return 0
}
