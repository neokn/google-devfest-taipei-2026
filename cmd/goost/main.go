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
	"github.com/neokn/goost/internal/infrastructure/agentsmd"
	"github.com/neokn/goost/internal/infrastructure/dotenv"
	"github.com/neokn/goost/internal/infrastructure/gemini"
	"github.com/neokn/goost/internal/infrastructure/gotoolchain"
	"github.com/neokn/goost/internal/infrastructure/mcp"
	"github.com/neokn/goost/internal/infrastructure/sandbox"
	"github.com/neokn/goost/internal/infrastructure/skills"
	"github.com/neokn/goost/internal/presentation/cli"
	"github.com/neokn/goost/internal/presentation/tui"

	adkagent "google.golang.org/adk/v2/agent"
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
	// toolsets are every toolset attached so far, MCP and skills together.
	toolsets []tool.Toolset
	// skillToolsets is the skills toolset alone (empty without a skills
	// directory). It is also in toolsets; the verifier gets only this part.
	skillToolsets []tool.Toolset
	skills        *skills.Catalog
	mcp           *mcp.Toolset
	// agentsMD is the workspace's AGENTS.md, read once at startup through the
	// sandbox's os.Root; empty when there is none or it could not be read.
	agentsMD string
	// agentsMDNotice says why AGENTS.md was not loaded when reading it failed.
	agentsMDNotice string
	closeFn        func() error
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

	// A broken AGENTS.md (a symlink out of the workspace, a directory) never
	// stops goost: it starts without the project rules and says why.
	rules, err := agentsmd.Load(sb.Root())
	var notice string
	if err != nil {
		notice = "AGENTS.md not loaded: " + err.Error()
	}

	return &runtimeTools{
		workDir:        sb.Dir(),
		tools:          combined,
		agentsMD:       rules,
		agentsMDNotice: notice,
		closeFn:        sb.Close,
	}, nil
}

// readOnlyToolNames are the only local tools the planner sub-agent and the
// read-only workflow members get. The planner also gets the web tools and the
// MCP and skills toolsets (see subAgentOptions).
var readOnlyToolNames = []string{"list_files", "read_file"}

// selectTools returns the tools named in names, in that order, and fails when any
// is missing so the planner never silently loses a capability.
func selectTools(all []tool.Tool, names ...string) ([]tool.Tool, error) {
	byName := make(map[string]tool.Tool, len(all))
	for _, t := range all {
		byName[t.Name()] = t
	}
	out := make([]tool.Tool, 0, len(names))
	for _, n := range names {
		t, ok := byName[n]
		if !ok {
			return nil, fmt.Errorf("tool %q is not registered", n)
		}
		out = append(out, t)
	}
	return out, nil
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
	reserved, err := reservedToolNames(ctx, rt)
	if err != nil {
		return nil, err
	}
	ts, errs := mcp.Connect(ctx, cfg, rt.workDir, mcp.Options{
		Reserved:    reserved,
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

// reservedToolNames lists every tool name an MCP tool must not take: the tools
// attached so far, the Gemini web tools the executor, planner and implementer
// carry next to MCP, and transfer_to_agent, which ADK adds to the executor and
// the planner (a duplicate fails the whole model turn; see adk.TransferToolName).
// goost's own tools win over same-named MCP tools: they are the ones the sandbox
// and skills rules cover. exit_loop is not reserved: only the verifier has it,
// and the verifier mounts no MCP toolset (only skills). If the verifier ever
// gets the MCP toolset, add "exit_loop" to the names returned here.
func reservedToolNames(ctx context.Context, rt *runtimeTools) ([]string, error) {
	names := []string{adk.TransferToolName}
	for _, t := range slices.Concat(rt.tools, webTools()) {
		names = append(names, t.Name())
	}
	for _, ts := range rt.toolsets {
		more, err := mcp.ToolNames(ctx, ts)
		if err != nil {
			return nil, err
		}
		names = append(names, more...)
	}
	return names, nil
}

// mcpProblems reports servers and tools skipped while the agent runs.
func (rt *runtimeTools) mcpProblems() []string {
	if rt.mcp == nil {
		return nil
	}
	return rt.mcp.Problems()
}

func attachSkills(ctx context.Context, rt *runtimeTools, skillsDir string) error {
	cat, err := skills.Load(ctx, skills.Config{
		WorkDir: rt.workDir,
		Dirs:    skills.ParseDirList(skillsDir),
	})
	if err != nil {
		return err
	}
	rt.skills = cat
	prev := rt.closeFn
	rt.closeFn = func() error { return errors.Join(cat.Close(), prev()) }
	if ts := cat.Toolset(); ts != nil {
		rt.toolsets = append(rt.toolsets, ts)
		rt.skillToolsets = append(rt.skillToolsets, ts)
	}
	return nil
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

	if err := attachSkills(ctx, rt, cfg.SkillsDir); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	// After skills: attachMCP reserves the names of every tool attached so far.
	mcpNotices, err := attachMCP(ctx, rt, cfg.Prompt == "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	startupNotices := mcpNotices
	if rt.agentsMDNotice != "" {
		startupNotices = append([]string{rt.agentsMDNotice}, mcpNotices...)
	}

	if cfg.Prompt != "" {
		uc, err := newSendPrompt(ctx, cfg, rt)
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		for _, n := range startupNotices {
			fmt.Fprintln(os.Stderr, n)
		}
		code := cli.RunPrompt(ctx, uc, cfg.Prompt, os.Stdout, os.Stderr)
		for _, p := range rt.mcpProblems() {
			fmt.Fprintln(os.Stderr, p)
		}
		os.Exit(code)
	}

	if cfg.Web {
		if err := serveWeb(cfg, rt, startupNotices); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			_ = rt.closeFn()
			os.Exit(1)
		}
		return
	}

	reloader := gotoolchain.Builder{
		RepoDir: rt.workDir,
		Target:  gotoolchain.DefaultTarget(rt.workDir),
	}
	gotoolchain.CleanupOldBinaries(reloader.Target)

	model := tui.New(tui.Deps{
		Model:    cfg.Model,
		AuthInfo: cfg.AuthSummary(),
		NewSendPrompt: func(ctx context.Context) (*sendprompt.SendPrompt, error) {
			return newSendPrompt(ctx, cfg, rt)
		},
		Reload:         reloader.BuildAndSwap,
		AgentsMDLoaded: rt.agentsMD != "",
		Notices:        func() []string { return append(append([]string(nil), startupNotices...), rt.mcpProblems()...) },
		ListSkills: func(ctx context.Context) ([]tui.SkillInfo, error) {
			if rt.skills == nil {
				return nil, nil
			}
			list, err := rt.skills.List(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]tui.SkillInfo, len(list))
			for i, s := range list {
				out[i] = tui.SkillInfo{Name: s.Name, Description: s.Description}
			}
			return out, nil
		},
	})
	if err := tui.Run(model); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	if next := model.ReloadBinary(); next != "" {
		_ = rt.closeFn()
		if err := gotoolchain.Exec(next, os.Args, os.Environ()); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
	}
}

// subAgentOptions is what the sub-agents carry. The planner and the executor
// also get the project rules from AGENTS.md. The planner gets the read-only
// local tools plus every toolset (MCP and skills), so it cannot edit files or
// run commands, but an MCP tool may still act on an external system. The
// executor and implementer get every tool and toolset. The verifier gets only
// the skills toolset (SkillToolsets), never MCP. All of them get the Gemini web
// tools.
func subAgentOptions(rt *runtimeTools) (adk.SubAgentOptions, error) {
	readOnly, err := selectTools(rt.tools, readOnlyToolNames...)
	if err != nil {
		return adk.SubAgentOptions{}, err
	}
	return adk.SubAgentOptions{
		ProjectInstructions: rt.agentsMD,
		ReadOnlyTools:       readOnly,
		Tools:               rt.tools,
		Toolsets:            rt.toolsets,
		SkillToolsets:       rt.skillToolsets,
		WebTools:            webTools(),
	}, nil
}

// webTools are the Gemini built-in tools every sub-agent gets.
func webTools() []tool.Tool {
	return []tool.Tool{geminitool.GoogleSearch{}, geminitool.UrlContext{}}
}

// rootAgentInputs builds the model and the coordinator options shared by the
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
	subOpts, err := subAgentOptions(rt)
	if err != nil {
		return nil, adk.Options{}, err
	}
	// Built fresh for every assistant: ADK binds each sub-agent to one parent.
	subAgents, err := adk.BuildSubAgents(llm, subOpts)
	if err != nil {
		return nil, adk.Options{}, err
	}
	return llm, coordinatorOptions(rt, subAgents), nil
}

// coordinatorOptions configures the root agent: the coordinator instruction,
// the project rules from AGENTS.md after it, and the sub-agents.
func coordinatorOptions(rt *runtimeTools, subAgents []adkagent.Agent) adk.Options {
	return adk.Options{
		Instruction:         adk.CoordinatorInstruction,
		ProjectInstructions: rt.agentsMD,
		SubAgents:           subAgents,
	}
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
