package adk

import (
	"testing"

	"google.golang.org/genai"
)

func TestThinkingLevel(t *testing.T) {
	for effort, want := range map[string]genai.ThinkingLevel{
		"minimal": genai.ThinkingLevelMinimal,
		"low":     genai.ThinkingLevelLow,
		"medium":  genai.ThinkingLevelMedium,
		"high":    genai.ThinkingLevelHigh,
	} {
		if got, err := ThinkingLevel(effort); err != nil || got != want {
			t.Errorf("ThinkingLevel(%q) = %q, %v; want %q", effort, got, err, want)
		}
	}
	if _, err := ThinkingLevel("HIGH"); err == nil {
		t.Error("unvalidated effort name accepted")
	}
}
