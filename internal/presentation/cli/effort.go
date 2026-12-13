package cli

import (
	"fmt"
	"slices"
	"strings"
)

// DefaultEffort is the thinking effort used when none is configured.
const DefaultEffort = "high"

// Efforts are the accepted thinking efforts, lowest first. They are plain
// names here; the ADK adapter maps them to the model's thinking levels.
var Efforts = []string{"minimal", "low", "medium", "high"}

// ParseEffort returns raw as one of Efforts, ignoring case and surrounding
// space, or an error that lists the choices.
func ParseEffort(raw string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(raw))
	if slices.Contains(Efforts, e) {
		return e, nil
	}
	return "", fmt.Errorf("unknown effort %q (choose: %s)", raw, strings.Join(Efforts, ", "))
}
