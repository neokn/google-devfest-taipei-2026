// Package adktest provides a scripted model.LLM so adapter tests never call Gemini.
package adktest

import (
	"context"
	"iter"
	"sync"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

// Step is one scripted model turn. Tests use it so the suite never calls Gemini.
type Step func(req *model.LLMRequest) (*model.LLMResponse, error)

// ScriptedLLM is a model.LLM that replays Steps in order.
// A turn past the end of the script returns a short text reply.
type ScriptedLLM struct {
	ModelName string
	Steps     []Step

	mu sync.Mutex
	i  int
}

// Name implements model.LLM.
func (s *ScriptedLLM) Name() string {
	if s.ModelName != "" {
		return s.ModelName
	}
	return "scripted-llm"
}

// GenerateContent implements model.LLM.
func (s *ScriptedLLM) GenerateContent(ctx context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if err := ctx.Err(); err != nil {
			yield(nil, err)
			return
		}
		s.mu.Lock()
		idx := s.i
		s.i++
		steps := s.Steps
		s.mu.Unlock()

		if idx >= len(steps) || steps[idx] == nil {
			yield(TextResponse("done"), nil)
			return
		}
		resp, err := steps[idx](req)
		if err != nil {
			yield(nil, err)
			return
		}
		if resp == nil {
			resp = TextResponse("done")
		}
		yield(resp, nil)
	}
}

// TextResponse is a finished model message.
func TextResponse(text string) *model.LLMResponse {
	return &model.LLMResponse{
		Content: genai.NewContentFromText(text, genai.RoleModel),
	}
}

// ToolCallResponse is a model turn that invokes one function.
func ToolCallResponse(id, name string, args map[string]any) *model.LLMResponse {
	return &model.LLMResponse{
		Content: &genai.Content{
			Role: genai.RoleModel,
			Parts: []*genai.Part{{
				FunctionCall: &genai.FunctionCall{
					ID:   id,
					Name: name,
					Args: args,
				},
			}},
		},
	}
}

// ProposalID finds the id field of a propose_edit function response in req.
func ProposalID(req *model.LLMRequest) string {
	if req == nil {
		return ""
	}
	for _, content := range req.Contents {
		if content == nil {
			continue
		}
		for _, part := range content.Parts {
			if part == nil || part.FunctionResponse == nil || part.FunctionResponse.Name != "propose_edit" {
				continue
			}
			if id, ok := part.FunctionResponse.Response["id"].(string); ok {
				return id
			}
		}
	}
	return ""
}
