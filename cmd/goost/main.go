package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/neokn/goost/internal/core/component/conversation/application/usecase/sendprompt"
	"github.com/neokn/goost/internal/infrastructure/adk"
	"github.com/neokn/goost/internal/infrastructure/dotenv"
	"github.com/neokn/goost/internal/infrastructure/gemini"
	"github.com/neokn/goost/internal/infrastructure/mcp"
	"github.com/neokn/goost/internal/infrastructure/sandbox"
	"github.com/neokn/goost/internal/presentation/cli"
	"github.com/neokn/goost/internal/presentation/tui"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/geminitool"
)

var defaultAllowedBins = map[string]bool{
	"git":   true,
	"go":    true,
	"gofmt": true,
	"ls":    true,
	"cat":   true,
	"head":  true,
	"tail":  true,
	"wc":    true,
	"grep":  true,
	"rg":    true,
	"find":  true,
	"sort":  true,
	"uniq":  true,
	"diff":  true,
	"sed":   true,
	"awk":   true,
	"tr":    true,
	"cut":   true,
	"pwd":   true,
	"env":   true,
}

type runtimeTools struct {
	workDir string
	tools   []tool.Tool
	// toolsets are every toolset attached so far (the MCP toolset).
	toolsets []tool.Toolset
	mcp      *mcp.Toolset
	closeFn  func() error
}

func initRuntimeTools(workDir string) (*runtimeTools, error) {
	sb, err := sandbox.Open(workDir)
	if err != nil {
		return nil, err
	}

	wsTools, err := sb.WorkspaceTools()
	if err != nil {
		_ = sb.Close()
		return nil, err
	}

	fileTools, err := sb.FileTools()
	if err != nil {
		_ = sb.Close()
		return nil, err
	}

	shellTool, err := sb.ShellTool(defaultAllowedBins)
	if err != nil {
		_ = sb.Close()
		return nil, err
	}

	// list_files and edit_file (WorkspaceTools), read_file and write_file (FileTools),
	// and run_shell, all sharing the sandbox's single os.Root.
	combined := make([]tool.Tool, 0, len(wsTools)+len(fileTools)+1)
	combined = append(combined, wsTools...)
	combined = append(combined, fileTools...)
	combined = append(combined, shellTool)

	return &runtimeTools{
		workDir: sb.Dir(),
		tools:   combined,
		closeFn: sb.Close,
	}, nil
}

// attachMCP connects the MCP servers listed in the workspace's .mcp.json. When
// interactive (the TUI and --web, not -p), an HTTP server that needs OAuth opens
// the browser for sign-in during startup; tokens go to the system keychain. The
// file is read once, here at startup, and the sandbox denies the agent writing
// it (sandbox.Policy.ProtectedFiles), so the agent cannot choose the commands
// goost runs outside the sandbox. It returns notices for unset ${VAR}s and
// servers that failed to start; a broken server never stops goost.
func attachMCP(ctx context.Context, rt *runtimeTools, interactive bool) ([]string, error) {
	cfg, err := mcp.LoadConfig(filepath.Join(rt.workDir, mcp.ConfigFile))
	if err != nil {
		return nil, err
	}
	notices := cfg.Warnings
	if len(cfg.Servers) == 0 {
		return notices, nil
	}
	ts, errs := mcp.Connect(ctx, cfg, rt.workDir, mcp.Options{
		Reserved:    reservedToolNames(rt),
		Interactive: interactive,
		Notify:      func(s string) { fmt.Fprintln(os.Stderr, s) },
	})
	for _, e := range errs {
		notices = append(notices, e.Error())
	}
	rt.mcp = ts
	rt.toolsets = append(rt.toolsets, ts)
	prev := rt.closeFn
	rt.closeFn = func() error { return errors.Join(ts.Close(), prev()) }
	if names := ts.Servers(); len(names) > 0 {
		notices = append(notices, "MCP servers: "+strings.Join(names, ", "))
	}
	return notices, nil
}

// reservedToolNames lists every tool name an MCP tool must not take: goost's
// own tools and the Gemini web tools the root agent carries next to MCP. goost's
// own tools win over same-named MCP tools: they are the ones the sandbox rules
// cover.
func reservedToolNames(rt *runtimeTools) []string {
	var names []string
	for _, t := range slices.Concat(rt.tools, webTools()) {
		names = append(names, t.Name())
	}
	return names
}

// mcpProblems reports servers and tools skipped while the agent runs.
func (rt *runtimeTools) mcpProblems() []string {
	if rt.mcp == nil {
		return nil
	}
	return rt.mcp.Problems()
}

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

	// The current launch directory is the workspace: file tools stay inside it, and
	// shell commands may write only there and to temp (see sandbox.Policy).
	rt, err := initRuntimeTools(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	defer func() { _ = rt.closeFn() }()

	mcpNotices, err := attachMCP(ctx, rt, cfg.Prompt == "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	if cfg.Prompt != "" {
		uc, err := newSendPrompt(ctx, cfg, rt)
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		for _, n := range mcpNotices {
			fmt.Fprintln(os.Stderr, n)
		}
		code := cli.RunPrompt(ctx, uc, cfg.Prompt, os.Stdout, os.Stderr)
		for _, p := range rt.mcpProblems() {
			fmt.Fprintln(os.Stderr, p)
		}
		os.Exit(code)
	}

	if cfg.Web {
		if err := serveWeb(cfg, rt, mcpNotices); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			_ = rt.closeFn()
			os.Exit(1)
		}
		return
	}

	model := tui.New(tui.Deps{
		Model:    cfg.Model,
		AuthInfo: cfg.AuthSummary(),
		NewSendPrompt: func(ctx context.Context) (*sendprompt.SendPrompt, error) {
			return newSendPrompt(ctx, cfg, rt)
		},
		Notices: func() []string { return append(append([]string(nil), mcpNotices...), rt.mcpProblems()...) },
	})
	if err := tui.Run(model); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}

// webTools are the Gemini built-in tools the root agent carries next to its own.
func webTools() []tool.Tool {
	return []tool.Tool{geminitool.GoogleSearch{}, geminitool.UrlContext{}}
}

// rootOptions is what the root agent carries: every local tool (list_files,
// read_file, write_file, edit_file, run_shell) and the Gemini web tools, plus
// every toolset (MCP).
func rootOptions(rt *runtimeTools) adk.Options {
	return adk.Options{
		Instruction: adk.Instruction,
		Tools:       slices.Concat(rt.tools, webTools()),
		Toolsets:    rt.toolsets,
	}
}

// rootAgentInputs builds the model and the root agent options shared by the
// TUI, -p and the web UI.
func rootAgentInputs(ctx context.Context, cfg cli.Config, rt *runtimeTools) (model.LLM, adk.Options, error) {
	llm, err := gemini.New(ctx, gemini.Config{
		Model:    cfg.Model,
		Project:  cfg.Project,
		Location: cfg.Location,
		APIKey:   cfg.APIKey,
	})
	if err != nil {
		return nil, adk.Options{}, err
	}
	return llm, rootOptions(rt), nil
}

func newAssistant(ctx context.Context, cfg cli.Config, rt *runtimeTools) (*adk.Assistant, error) {
	llm, opts, err := rootAgentInputs(ctx, cfg, rt)
	if err != nil {
		return nil, err
	}
	return adk.New(ctx, llm, opts)
}

// serveWeb runs the ADK developer web UI until Ctrl-C.
func serveWeb(cfg cli.Config, rt *runtimeTools, notices []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	llm, opts, err := rootAgentInputs(ctx, cfg, rt)
	if err != nil {
		return err
	}
	root, err := adk.NewRootAgent(llm, opts)
	if err != nil {
		return err
	}
	for _, n := range append(notices, rt.mcpProblems()...) {
		fmt.Fprintln(os.Stderr, n)
	}
	return adk.ServeWeb(ctx, root, cfg.Port)
}

// newSendPrompt wires the ADK adapter behind the send-prompt use case.
func newSendPrompt(ctx context.Context, cfg cli.Config, rt *runtimeTools) (*sendprompt.SendPrompt, error) {
	adapter, err := newAssistant(ctx, cfg, rt)
	if err != nil {
		return nil, err
	}
	return sendprompt.New(adapter), nil
}
