package adk

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestServeWebListsGoostOnLoopbackAndStopsWithContext(t *testing.T) {
	root, err := NewRootAgent(&adktest.ScriptedLLM{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeWeb(ctx, root, port) }()

	base := "http://localhost:" + itoa(port)
	var apps []string
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := http.Get(base + "/api/list-apps")
		if err == nil {
			err = json.NewDecoder(resp.Body).Decode(&apps)
			resp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("web server never answered: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(apps) != 1 || apps[0] != "goost" {
		t.Fatalf("apps = %v, want [goost]", apps)
	}

	// The UI is served from the same server, and only on loopback.
	resp, err := http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		t.Fatalf("GET / = %d, want the web UI", resp.StatusCode)
	}
	if ip := externalIP(); ip != "" {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, itoa(port)), time.Second); err == nil {
			c.Close()
			t.Fatalf("web server reachable on %s, want loopback only", ip)
		}
	}

	// Web pages must not drive the agent: a rebound host name and a
	// cross-site POST are refused, a same-origin POST is allowed.
	for _, c := range []struct {
		name, method, path, host, origin string
		want                             int
	}{
		{"rebound Host", http.MethodGet, "/api/list-apps", "evil.example:" + itoa(port), "", http.StatusForbidden},
		{"cross-site POST", http.MethodPost, "/api/apps/goost/users/u/sessions", "", "http://evil.example", http.StatusForbidden},
		{"null Origin POST", http.MethodPost, "/api/apps/goost/users/u/sessions", "", "null", http.StatusForbidden},
		{"same-origin POST", http.MethodPost, "/api/apps/goost/users/u/sessions", "", base, http.StatusOK},
	} {
		req, err := http.NewRequest(c.method, base+c.path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if c.host != "" {
			req.Host = c.host
		}
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", c.name, resp.StatusCode, c.want)
		}
	}

	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("ServeWeb returned %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("ServeWeb did not stop after the context ended")
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// externalIP returns a non-loopback IPv4 address of this machine, or "".
func externalIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil {
			return n.IP.String()
		}
	}
	return ""
}
