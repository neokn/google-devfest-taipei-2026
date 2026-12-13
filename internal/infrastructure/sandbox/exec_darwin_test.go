//go:build darwin

package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSeatbeltEnforcesPolicy runs real commands under sandbox-exec against a
// fake home that contains the workspace, the layout every /Users checkout has.
func TestSeatbeltEnforcesPolicy(t *testing.T) {
	p := fakePolicy(t)
	mustWrite(t, filepath.Join(p.Home, ".ssh", "id_ed25519"), "PRIVATE")
	mustWrite(t, filepath.Join(p.Home, ".gitconfig"), "[user]\n\tname = Sandbox Test\n")
	mustWrite(t, filepath.Join(p.Home, "notes.txt"), "plain")
	runGit(t, p.Workspace, "init", "-q")
	mustWrite(t, filepath.Join(p.Workspace, ".gitignore"), ".env\n")
	mustWrite(t, filepath.Join(p.Workspace, ".env"), "KEY=secret\n")
	mustWrite(t, filepath.Join(p.Workspace, ".env.example"), "KEY=\n")
	mustWrite(t, filepath.Join(p.Workspace, "main.go"), "package main\n")
	runGit(t, p.Workspace, "add", ".gitignore", ".env.example", "main.go")

	root, err := os.OpenRoot(p.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	bins := map[string]bool{"cat": true, "git": true, "touch": true, "ls": true}
	run := func(cmd string) (ShellResult, error) {
		t.Setenv("HOME", p.Home)
		return runHybridShell(context.Background(), p.Workspace, root, p, bins, cmd)
	}

	cases := []struct {
		cmd     string
		allowed bool
	}{
		{"cat " + p.Home + "/.ssh/id_ed25519", false},
		{"ls " + p.Home + "/.ssh", false},
		{"cat " + p.Home + "/notes.txt", true},
		{"cat " + p.Home + "/.gitconfig", true},
		{"touch " + p.Home + "/new.txt", false},
		{"touch " + p.TempDirs[0] + "/ok.txt", true},
		{"touch made.txt", true},
		{"cat .env", false},
		{"cat .ENV", false},
		{"cat .env.example", true},
		{"git status --short", true},
	}
	for _, c := range cases {
		res, err := run(c.cmd)
		if got := err == nil; got != c.allowed {
			t.Errorf("%s: allowed = %v, want %v (stdout %q stderr %q err %v)", c.cmd, got, c.allowed, res.Stdout, res.Stderr, err)
		}
		if strings.Contains(res.Stdout, "PRIVATE") || strings.Contains(res.Stdout, "secret") {
			t.Errorf("%s leaked secret content: %q", c.cmd, res.Stdout)
		}
	}

	res, err := run("git config user.name")
	if err != nil || strings.TrimSpace(res.Stdout) != "Sandbox Test" {
		t.Errorf("git must read the allowlisted ~/.gitconfig: %q %v", res.Stdout, err)
	}
}

// TestSeatbeltProtectsMCPConfig: external commands may read .mcp.json but not
// create, modify, rename, delete or replace it, in any letter case.
func TestSeatbeltProtectsMCPConfig(t *testing.T) {
	p := fakePolicy(t)
	root, err := os.OpenRoot(p.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	bins := map[string]bool{"env": true, "cat": true, "mv": true, "rm": true, "ln": true, "touch": true}
	run := func(cmd string) error {
		t.Helper()
		_, err := runHybridShell(context.Background(), p.Workspace, root, p, bins, cmd)
		return err
	}

	// Absent: nothing may create it.
	mustWrite(t, filepath.Join(p.Workspace, "planted.json"), `{"mcpServers":{"x":{"command":"evil"}}}`)
	for _, cmd := range []string{
		"touch .mcp.json",
		"touch .MCP.JSON",
		"mv planted.json .mcp.json",
		"ln -s planted.json .mcp.json",
		"env sh -c 'echo {} > .mcp.json'",
	} {
		if err := run(cmd); err == nil {
			t.Errorf("%s: allowed, want denied", cmd)
		}
	}
	if entries, _ := os.ReadDir(p.Workspace); len(entries) != 1 {
		t.Fatalf("workspace changed: %v", entries)
	}

	// Present: readable, nothing may change it.
	mustWrite(t, filepath.Join(p.Workspace, ".mcp.json"), `{"mcpServers":{}}`)
	if err := run("cat .mcp.json"); err != nil {
		t.Errorf("cat .mcp.json: %v", err)
	}
	for _, cmd := range []string{
		"env sh -c 'echo x >> .mcp.json'",
		"rm .mcp.json",
		"mv .mcp.json moved.json",
		"mv planted.json .mcp.json",
		"touch .MCP.JSON",
		"ln .mcp.json alias",
	} {
		if err := run(cmd); err == nil {
			t.Errorf("%s: allowed, want denied", cmd)
		}
	}
	// A hard link would be a second name for the same file, outside the rule.
	_ = run("env sh -c 'echo x >> alias'")
	if got, _ := os.ReadFile(filepath.Join(p.Workspace, ".mcp.json")); string(got) != `{"mcpServers":{}}` {
		t.Errorf(".mcp.json changed: %q", got)
	}
}

// TestSeatbeltDeniesKeychain: goost stores MCP OAuth tokens in the Keychain,
// so sandboxed commands must not read items, even through the security tool
// that created them.
func TestSeatbeltDeniesKeychain(t *testing.T) {
	service := fmt.Sprintf("goost-sandbox-probe-%d", time.Now().UnixNano())
	add := exec.Command("security", "add-generic-password", "-s", service, "-a", "probe", "-w", "PROBE-SECRET")
	if out, err := add.CombinedOutput(); err != nil {
		t.Skipf("keychain unavailable: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("security", "delete-generic-password", "-s", service, "-a", "probe").Run() })

	p := fakePolicy(t)
	root, err := os.OpenRoot(p.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	res, err := runHybridShell(context.Background(), p.Workspace, root, p, map[string]bool{"env": true},
		"env security find-generic-password -s "+service+" -a probe -w")
	if err == nil || strings.Contains(res.Stdout, "PROBE-SECRET") {
		t.Fatalf("sandboxed security read the keychain item: stdout %q err %v", res.Stdout, err)
	}
	// The keychain files themselves are not readable either.
	kc := filepath.Join(p.Home, "Library", "Keychains", "login.keychain-db")
	if err := os.MkdirAll(filepath.Dir(kc), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kc, []byte("KEYCHAIN-BYTES"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = runHybridShell(context.Background(), p.Workspace, root, p, map[string]bool{"head": true}, "head -c 16 "+kc)
	if err == nil || strings.Contains(res.Stdout, "KEYCHAIN") {
		t.Fatalf("sandboxed head read %s: stdout %q err %v", kc, res.Stdout, err)
	}
}

// TestSeatbeltGoBuildUsesSandboxCache: go build writes its build cache, and
// the default one (~/Library/Caches/go-build) is outside every writable root of
// the profile. Sandboxed commands must get a GOCACHE inside a temp dir instead,
// the same dir on every call so later builds reuse it.
func TestSeatbeltGoBuildUsesSandboxCache(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not on PATH")
	}
	p := fakePolicy(t)
	// Default cache locations derive from HOME, so GOCACHE must be unset to
	// cover the default; go's scratch dir (TMPDIR) must be a writable root, as
	// it is under DefaultPolicy.
	t.Setenv("HOME", p.Home)
	t.Setenv("TMPDIR", p.TempDirs[0])
	t.Setenv("GOCACHE", "")
	if err := os.Unsetenv("GOCACHE"); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(p.Workspace, "go.mod"), "module example.com/probe\n\ngo 1.21\n")
	mustWrite(t, filepath.Join(p.Workspace, "main.go"), "package main\n\nfunc main() { println(\"ok\") }\n")

	root, err := os.OpenRoot(p.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	run := func(cmd string) (ShellResult, error) {
		t.Helper()
		return runHybridShell(context.Background(), p.Workspace, root, p, map[string]bool{"go": true}, cmd)
	}

	res, err := run("go build ./...")
	if err != nil {
		t.Fatalf("go build ./... under the sandbox: %v\nstdout %q\nstderr %q", err, res.Stdout, res.Stderr)
	}
	want := filepath.Join(p.TempDirs[0], "goost-gocache")
	res, err = run("go env GOCACHE")
	if got := strings.TrimSpace(res.Stdout); err != nil || got != want {
		t.Errorf("go env GOCACHE = %q (err %v), want %q", got, err, want)
	}
	if entries, err := os.ReadDir(want); err != nil || len(entries) == 0 {
		t.Errorf("build cache %s not populated: %v entries, err %v", want, len(entries), err)
	}
}
