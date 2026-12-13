package adk

import (
	"fmt"

	"google.golang.org/genai"
)

// thinkingLevels maps goost's effort names (cli.Efforts) to Gemini thinking
// levels.
var thinkingLevels = map[string]genai.ThinkingLevel{
	"minimal": genai.ThinkingLevelMinimal,
	"low":     genai.ThinkingLevelLow,
	"medium":  genai.ThinkingLevelMedium,
	"high":    genai.ThinkingLevelHigh,
}

// ThinkingLevel returns the Gemini thinking level for an effort name. The
// name must already be validated; an unknown one is an error, not a default.
func ThinkingLevel(effort string) (genai.ThinkingLevel, error) {
	level, ok := thinkingLevels[effort]
	if !ok {
		return "", fmt.Errorf("unknown effort %q", effort)
	}
	return level, nil
}
