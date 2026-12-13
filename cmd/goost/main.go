package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/neokn/goost/internal/core/component/conversation/application/usecase/sendprompt"
	"github.com/neokn/goost/internal/infrastructure/adk"
	"github.com/neokn/goost/internal/infrastructure/dotenv"
	"github.com/neokn/goost/internal/infrastructure/gemini"
	"github.com/neokn/goost/internal/presentation/cli"
	"github.com/neokn/goost/internal/presentation/tui"

	"google.golang.org/adk/v2/model"
)

func main() {
	if err := dotenv.Load("."); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	cfg, err := cli.Parse(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fmt.Println(cli.Usage())
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(2)
	}

	ctx := context.Background()

	if cfg.Prompt != "" {
		uc, err := newSendPrompt(ctx, cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		os.Exit(cli.RunPrompt(ctx, uc, cfg.Prompt, os.Stdout, os.Stderr))
	}

	if cfg.Web {
		if err := serveWeb(cfg); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		return
	}

	model := tui.New(tui.Deps{
		Model:    cfg.Model,
		AuthInfo: cfg.AuthSummary(),
		NewSendPrompt: func(ctx context.Context) (*sendprompt.SendPrompt, error) {
			return newSendPrompt(ctx, cfg)
		},
	})
	if err := tui.Run(model); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}

// rootAgentInputs builds the model and the root agent options shared by the
// TUI, -p and the web UI. The root agent has no tools and uses the adk
// package's default instruction.
func rootAgentInputs(ctx context.Context, cfg cli.Config) (model.LLM, adk.Options, error) {
	llm, err := gemini.New(ctx, gemini.Config{
		Model:    cfg.Model,
		Project:  cfg.Project,
		Location: cfg.Location,
		APIKey:   cfg.APIKey,
	})
	if err != nil {
		return nil, adk.Options{}, err
	}
	return llm, adk.Options{}, nil
}

func newAssistant(ctx context.Context, cfg cli.Config) (*adk.Assistant, error) {
	llm, opts, err := rootAgentInputs(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return adk.New(ctx, llm, opts)
}

// serveWeb runs the ADK developer web UI until Ctrl-C.
func serveWeb(cfg cli.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	llm, opts, err := rootAgentInputs(ctx, cfg)
	if err != nil {
		return err
	}
	root, err := adk.NewRootAgent(llm, opts)
	if err != nil {
		return err
	}
	return adk.ServeWeb(ctx, root, cfg.Port)
}

// newSendPrompt wires the ADK adapter behind the send-prompt use case.
func newSendPrompt(ctx context.Context, cfg cli.Config) (*sendprompt.SendPrompt, error) {
	adapter, err := newAssistant(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return sendprompt.New(adapter), nil
}
