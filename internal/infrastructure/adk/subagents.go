package adk

import (
	"fmt"
	"slices"

	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
)

// Sub-agent names, used by the coordinator instruction and transfer_to_agent.
const (
	PlannerName  = "planner"
	ExecutorName = "executor"
)

// TransferToolName is the tool ADK adds, on its own, to every agent that can
// hand off to another one: the coordinator, the planner and the executor here
// (the workflow members cannot transfer). ADK registers it by name while it builds each
// request (internal/llminternal/agent_transfer.go, AgentTransferRequestProcessor)
// and then fails with "duplicate tool" when a tool of the same name from the
// agent's own Tools or Toolsets is added after it (tool/toolutils.PackTool). A
// toolset that mounts on such an agent, such as MCP, must therefore not expose it.
const TransferToolName = "transfer_to_agent"

// CoordinatorInstruction tells the root agent when to hand off to each sub-agent.
const CoordinatorInstruction = `You are goost, the coordinator agent running inside the terminal.
Delegate work to your specialized sub-agents with transfer_to_agent:
- Transfer to "planner" when the user asks to analyze the codebase or design a plan without executing it (it does not edit files or run commands; it can read the workspace, the web, MCP tools and skills).
- Transfer to "executor" when the user wants to edit files, run commands, query MCP tools, apply skills, search the web, read a URL, or carry out concrete steps.
When a request has both a planning part and an execution part, start with planner.
- Transfer to "plan_and_review" when the user wants a plan that is drafted and then reviewed before anything is changed.
- Transfer to "parallel_review" when the user asks for a code review, especially security and performance.
- Transfer to "implement_and_verify" when the user wants a change made and verified with build and tests until it passes.
For greetings or direct questions you can answer without tools, reply directly. Be concise and clear.`

// SubAgentOptions configures the planner and executor sub-agents.
type SubAgentOptions struct {
	// ThinkingLevel applies to both sub-agents; empty means High, as in New.
	ThinkingLevel genai.ThinkingLevel
	// ReadOnlyTools are the only local tools the planner and the read-only
	// workflow members get (list_files, read_file). The planner also gets
	// Toolsets and WebTools; the workflow members get WebTools but no toolsets,
	// except that the verifier gets SkillToolsets.
	ReadOnlyTools []tool.Tool
	// Tools are every local tool, write_file, edit_file and run_shell included.
	// Only the executor and the implementer get all of them; the verifier gets
	// just run_shell from here.
	Tools []tool.Tool
	// Toolsets are everything that is not a local tool: MCP and skills. The
	// executor, the planner and the implementer get all of them. They do not let
	// the planner edit files or run commands, but an MCP tool may still act on an
	// external system.
	Toolsets []tool.Toolset
	// SkillToolsets is the skills part of Toolsets and nothing else, so the
	// verifier can use skills without getting MCP tools.
	SkillToolsets []tool.Toolset
	// WebTools are Gemini built-in tools, such as google_search and url_context,
	// that run on Google's side rather than on this machine. Every sub-agent
	// and workflow member gets them, because they only read the web.
	WebTools []tool.Tool
	// ProjectInstructions are the workspace's project rules (AGENTS.md). The
	// planner and the executor get them after their own instruction; the
	// workflow members do not.
	ProjectInstructions string
	// ModelFor, when set, picks the model for a sub-agent by name; nil or a nil
	// result means the shared model. Tests use it to script each agent.
	ModelFor func(agentName string) model.LLM
}

// BuildSubAgents creates a planner and a fully equipped executor for a
// coordinator to delegate to through transfer_to_agent, plus the workflow
// agents. The planner cannot edit files or run commands: it gets only the
// read-only local tools, the web tools, and the MCP and skills toolsets. ADK
// sets each agent's parent when it is attached, so build a fresh set for every
// coordinator.
func BuildSubAgents(llm model.LLM, opts SubAgentOptions) ([]adkagent.Agent, error) {
	if llm == nil {
		return nil, fmt.Errorf("model is required")
	}
	level := opts.ThinkingLevel
	if level == "" {
		level = genai.ThinkingLevelHigh
	}
	opts.ReadOnlyTools = slices.Concat(opts.ReadOnlyTools, opts.WebTools)
	opts.Tools = slices.Concat(opts.Tools, opts.WebTools)
	genCfg := func() *genai.GenerateContentConfig {
		return &genai.GenerateContentConfig{
			ThinkingConfig: &genai.ThinkingConfig{ThinkingLevel: level},
		}
	}

	plannerInst, plannerProvider := instructionFields(plannerInstruction, opts.ProjectInstructions)
	planner, err := llmagent.New(llmagent.Config{
		Name:                  PlannerName,
		Description:           "Analyzes the repository without editing files or running commands, can consult MCP tools and skills, and produces a clear, numbered execution plan.",
		Model:                 llm,
		Instruction:           plannerInst,
		InstructionProvider:   plannerProvider,
		GenerateContentConfig: genCfg(),
		Tools:                 opts.ReadOnlyTools,
		Toolsets:              opts.Toolsets,
	})
	if err != nil {
		return nil, fmt.Errorf("create planner sub-agent: %w", err)
	}

	executorInst, executorProvider := instructionFields(executorInstruction, opts.ProjectInstructions)
	executor, err := llmagent.New(llmagent.Config{
		Name:                  ExecutorName,
		Description:           "Executes concrete tasks using workspace tools, MCP tools, and skills.",
		Model:                 llm,
		Instruction:           executorInst,
		InstructionProvider:   executorProvider,
		GenerateContentConfig: genCfg(),
		Tools:                 opts.Tools,
		Toolsets:              opts.Toolsets,
	})
	if err != nil {
		return nil, fmt.Errorf("create executor sub-agent: %w", err)
	}

	workflows, err := buildWorkflows(llm, opts, genCfg)
	if err != nil {
		return nil, err
	}
	return append([]adkagent.Agent{planner, executor}, workflows...), nil
}

// plannerInstruction is the planner's own instruction, before any project rules.
const plannerInstruction = `You are the planner sub-agent.
You have read-only access to the workspace (list_files, read_file), and can search the web (google_search) or read a web page (url_context) when tools for them are available.
When MCP tools are available, use them to look up information. When skills are available, load a relevant one (load_skill and its related tools) for reference procedures.
Inspect the relevant files first, then output a concise, numbered step-by-step plan.
Do not edit files or run commands. When the plan is done, transfer back to goost if the user also asked for execution.`

// executorInstruction is the executor's own instruction, before any project rules.
const executorInstruction = `You are the executor sub-agent.
File tools (list_files, read_file, write_file, edit_file) work only inside the workspace.
run_shell may read outside it, except home dot directories such as ~/.ssh, but writes only to the workspace and temp directories.
Git-ignored .env files are off limits to every tool, and .mcp.json is read-only.
google_search and url_context, when available, look things up on the web.
Follow the plan, call local tools, MCP tools, or skills as needed, and report verified results concisely.`
