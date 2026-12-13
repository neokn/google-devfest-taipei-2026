package adk

import (
	"fmt"

	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/agent/workflowagents/loopagent"
	"google.golang.org/adk/v2/agent/workflowagents/parallelagent"
	"google.golang.org/adk/v2/agent/workflowagents/sequentialagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/exitlooptool"
)

// Workflow agent names, used by the coordinator instruction and transfer_to_agent.
const (
	PlanAndReviewName      = "plan_and_review"
	ParallelReviewName     = "parallel_review"
	ImplementAndVerifyName = "implement_and_verify"

	// VerifyMaxIterations bounds implement_and_verify when the checker never
	// calls exit_loop.
	VerifyMaxIterations = 3
)

// parallelMembers are the agents that run concurrently. Their streamed
// fragments would interleave, so Send forwards only their finished replies.
var parallelMembers = map[string]bool{
	"security_reviewer":    true,
	"performance_reviewer": true,
}

// buildWorkflows creates goost's deterministic workflow agents:
//
//   - plan_and_review (sequential): plan_drafter, then plan_reviewer; read-only.
//   - parallel_review (parallel): security_reviewer and performance_reviewer
//     review the same code at once; read-only.
//   - implement_and_verify (loop): implementer changes the code, verifier checks
//     it and calls exit_loop when done; at most VerifyMaxIterations rounds. The
//     implementer gets every tool and toolset; the verifier gets the read-only
//     tools, run_shell and exit_loop, and only the skills toolset, never MCP.
//
// Members cannot transfer away, so a workflow always runs to its end and the
// next user turn starts at the coordinator again.
func buildWorkflows(llm model.LLM, opts SubAgentOptions, genCfg func() *genai.GenerateContentConfig) ([]adkagent.Agent, error) {
	modelFor := func(name string) model.LLM {
		if opts.ModelFor != nil {
			if m := opts.ModelFor(name); m != nil {
				return m
			}
		}
		return llm
	}
	member := func(name, desc, instruction string, tools []tool.Tool, toolsets []tool.Toolset) (adkagent.Agent, error) {
		a, err := llmagent.New(llmagent.Config{
			Name:                     name,
			Description:              desc,
			Model:                    modelFor(name),
			Instruction:              instruction,
			GenerateContentConfig:    genCfg(),
			Tools:                    tools,
			Toolsets:                 toolsets,
			DisallowTransferToParent: true,
			DisallowTransferToPeers:  true,
		})
		if err != nil {
			return nil, fmt.Errorf("create %s: %w", name, err)
		}
		return a, nil
	}
	readOnly := opts.ReadOnlyTools

	drafter, err := member("plan_drafter", "Drafts a numbered plan.",
		`Inspect the relevant files read-only, then write a concise numbered implementation plan for the user's request. Do not edit anything.`,
		readOnly, nil)
	if err != nil {
		return nil, err
	}
	reviewer, err := member("plan_reviewer", "Reviews the drafted plan.",
		`Review the plan written just before you against the repository (read-only). List the 1-3 most important corrections or risks, then give the final revised plan.`,
		readOnly, nil)
	if err != nil {
		return nil, err
	}
	planAndReview, err := sequentialagent.New(sequentialagent.Config{AgentConfig: adkagent.Config{
		Name:        PlanAndReviewName,
		Description: "Drafts a plan, then reviews and revises it (read-only).",
		SubAgents:   []adkagent.Agent{drafter, reviewer},
	}})
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", PlanAndReviewName, err)
	}

	security, err := member("security_reviewer", "Reviews code for security issues.",
		`Read the code the user points at (read-only) and report the most important security issues, each with file:line and a fix. Say so if there are none.`,
		readOnly, nil)
	if err != nil {
		return nil, err
	}
	performance, err := member("performance_reviewer", "Reviews code for performance issues.",
		`Read the code the user points at (read-only) and report the most important performance issues, each with file:line and a fix. Say so if there are none.`,
		readOnly, nil)
	if err != nil {
		return nil, err
	}
	parallelReview, err := parallelagent.New(parallelagent.Config{AgentConfig: adkagent.Config{
		Name:        ParallelReviewName,
		Description: "Security and performance review of the same code, in parallel (read-only).",
		SubAgents:   []adkagent.Agent{security, performance},
	}})
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", ParallelReviewName, err)
	}

	exitLoop, err := exitlooptool.New()
	if err != nil {
		return nil, fmt.Errorf("create exit_loop: %w", err)
	}
	implementer, err := member("implementer", "Makes the requested code change.",
		`Make the requested change with the workspace tools. If the verifier reported problems in the previous round, fix exactly those. End with a short summary of what you changed.`,
		opts.Tools, opts.Toolsets)
	if err != nil {
		return nil, err
	}
	verifierTools := append([]tool.Tool(nil), readOnly...)
	for _, t := range opts.Tools {
		if t.Name() == "run_shell" {
			verifierTools = append(verifierTools, t) // to run go build / go test
		}
	}
	verifierTools = append(verifierTools, exitLoop)
	verifier, err := member("verifier", "Checks the change and ends the loop when it is done.",
		`Check the change just made: read the files and run the relevant build and tests with run_shell. When skills are available, load a relevant one (load_skill and its related tools) for the project's review or verification procedure. Do not edit files.
If everything passes and the request is met, call exit_loop and reply "verified". Otherwise list the exact problems for the implementer.`,
		verifierTools, opts.SkillToolsets)
	if err != nil {
		return nil, err
	}
	implementAndVerify, err := loopagent.New(loopagent.Config{
		AgentConfig: adkagent.Config{
			Name:        ImplementAndVerifyName,
			Description: "Implements a change and verifies it with build and tests, repeating until it passes.",
			SubAgents:   []adkagent.Agent{implementer, verifier},
		},
		MaxIterations: VerifyMaxIterations,
	})
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", ImplementAndVerifyName, err)
	}

	return []adkagent.Agent{planAndReview, parallelReview, implementAndVerify}, nil
}
