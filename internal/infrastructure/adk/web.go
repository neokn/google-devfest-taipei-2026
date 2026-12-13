package adk

import (
	"context"
	"fmt"
	"strconv"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/cmd/launcher"
	"google.golang.org/adk/v2/cmd/launcher/web"
	"google.golang.org/adk/v2/cmd/launcher/web/api"
	"google.golang.org/adk/v2/cmd/launcher/web/webui"
)

// webWriteTimeout bounds one streamed reply. ADK's defaults (15s for the
// server, 2m for SSE) cut off long agent turns such as parallel_review.
const webWriteTimeout = "15m"

// WebArgs are the ADK launcher arguments for the developer web UI on port:
// the REST API under /api and the UI at /, both on 127.0.0.1 only, because
// the API is unauthenticated and the agent can run shell commands. The UI's
// origin and its backend URL are derived from the same port so CORS matches.
// ADK's origin guard then refuses requests whose Host or Origin is not this
// origin, which stops DNS rebinding and cross-site requests from web pages.
// The debug API is on: it feeds the UI's Traces and agent graph panels, and
// shows nothing a local caller of the run API could not already see.
func WebArgs(port int) []string {
	origin := "http://localhost:" + strconv.Itoa(port)
	return []string{
		"-host", "127.0.0.1",
		"-port", strconv.Itoa(port),
		"-write-timeout", webWriteTimeout,
		"api", "-webui_address", origin, "-sse-write-timeout", webWriteTimeout, "-include_debug_api",
		"webui", "-api_server_address", origin + "/api",
	}
}

// ServeWeb runs the ADK developer web UI for root on 127.0.0.1:port until ctx
// ends. The launcher keeps its own in-memory sessions.
func ServeWeb(ctx context.Context, root adkagent.Agent, port int) error {
	l := web.NewLauncher(api.NewLauncher(), webui.NewLauncher())
	rest, err := l.Parse(WebArgs(port))
	if err != nil {
		return fmt.Errorf("web launcher: %w", err)
	}
	if len(rest) != 0 {
		return fmt.Errorf("web launcher: unexpected arguments %v", rest)
	}
	return l.Run(ctx, &launcher.Config{AgentLoader: adkagent.NewSingleLoader(root)})
}
