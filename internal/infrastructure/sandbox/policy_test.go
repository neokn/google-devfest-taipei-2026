package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func trySymlink(t *testing.T, oldname, newname string) bool {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		if runtime.GOOS == "windows" {
			t.Logf("skipping symlink check on Windows: %v", err)
			return false
		}
		t.Fatal(err)
	}
	return true
}

// fakePolicy builds a policy over a fake home holding a workspace, so tests
// never depend on the real user's home directory.
func fakePolicy(t *testing.T) Policy {
	t.Helper()
	base, err := realPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	ws := filepath.Join(home, "work", "repo")
	tmp := filepath.Join(base, "tmp")
	for _, d := range []string{ws, tmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return Policy{Home: home, Workspace: ws, TempDirs: []string{tmp}, HomeDotAllow: append([]string(nil), DefaultHomeDotAllow...), ProtectedFiles: append([]string(nil), DefaultProtectedFiles...)}
}

func TestIsSecretName(t *testing.T) {
	for name, want := range map[string]bool{
		".env": true, ".ENV": true, ".env.local": true, ".Env.Production": true, ".env.example": true,
		".envrc": false, "env": false, "prod.env": false, ".environment": false,
	} {
		if got := IsSecretName(name); got != want {
			t.Errorf("IsSecretName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestBlockedSecretsOnlyGitIgnored(t *testing.T) {
	p := fakePolicy(t)
	mustWrite(t, filepath.Join(p.Workspace, ".env"), "KEY=secret\n")
	mustWrite(t, filepath.Join(p.Workspace, "sub", ".env.local"), "KEY=secret\n")
	mustWrite(t, filepath.Join(p.Workspace, ".env.example"), "KEY=\n")

	// Outside a repository every .env* file is blocked.
	got, err := p.blockedSecrets()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("non-repo blocked = %v, want all 3", got)
	}

	runGit(t, p.Workspace, "init", "-q")
	mustWrite(t, filepath.Join(p.Workspace, ".gitignore"), ".env\n.env.local\n")
	got, err = p.blockedSecrets()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(p.Workspace, ".env"), filepath.Join(p.Workspace, "sub", ".env.local")}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("repo blocked = %v, want %v", got, want)
	}

	if err := p.rejectSecretPath(".env"); err == nil {
		t.Error("ignored .env must be rejected")
	}
	if err := p.rejectSecretPath(".env.example"); err != nil {
		t.Errorf("unignored .env.example must be allowed: %v", err)
	}
	if err := p.rejectSecretPath("main.go"); err != nil {
		t.Errorf("ordinary file rejected: %v", err)
	}
}

func TestSeatbeltProfileOrderAndQuoting(t *testing.T) {
	p := Policy{Home: "/Users/a.b", Workspace: "/Users/a.b/.hidden/ws", TempDirs: []string{"/private/tmp"}, HomeDotAllow: []string{".gitconfig"}}
	prof, err := seatbeltProfile(p, []string{"/Users/a.b/.hidden/ws/.env"})
	if err != nil {
		t.Fatal(err)
	}
	order := []string{
		"(deny file-write*)",
		`(allow file-write* (subpath "/private/tmp")`,
		`(deny file-read* (regex #"^/Users/a\.b/\.[^/]+(/|$)"))`,
		`(allow file-read* (subpath "/Users/a.b/.gitconfig"))`,
		`(allow file-read* file-write* (subpath "/Users/a.b/.hidden/ws"))`,
		`(deny file-read* file-write* (literal "/Users/a.b/.hidden/ws/.env"))`,
	}
	last := -1
	for _, rule := range order {
		i := strings.Index(prof, rule)
		if i < 0 {
			t.Fatalf("profile missing %s:\n%s", rule, prof)
		}
		if i < last {
			t.Fatalf("rule %s out of order (SBPL applies the last match):\n%s", rule, prof)
		}
		last = i
	}

	if _, err := seatbeltProfile(Policy{Home: "relative", Workspace: "/w"}, nil); err == nil {
		t.Error("relative path must be rejected")
	}
	if _, err := seatbeltProfile(Policy{Home: "/h", Workspace: `/w"x`}, nil); err == nil {
		t.Error("quote in path must be rejected")
	}
}

func TestBwrapMountArgs(t *testing.T) {
	p := fakePolicy(t)
	mustWrite(t, filepath.Join(p.Home, ".ssh", "id_ed25519"), "key")
	mustWrite(t, filepath.Join(p.Home, ".netrc"), "machine x")
	mustWrite(t, filepath.Join(p.Home, ".gitconfig"), "[user]")
	mustWrite(t, filepath.Join(p.Home, ".config", "git", "ignore"), "*.swp")
	mustWrite(t, filepath.Join(p.Workspace, ".env"), "KEY=1") // not a repo: blocked
	mustWrite(t, filepath.Join(p.Workspace, ".mcp.json"), "{}")

	args, err := bwrapMountArgs(p)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	idx := func(s string) int {
		i := strings.Index(joined, s)
		if i < 0 {
			t.Fatalf("args missing %q:\n%s", s, joined)
		}
		return i
	}
	h := p.Home
	root := idx("--ro-bind / /")
	ssh := idx("--tmpfs " + filepath.Join(h, ".ssh"))
	cfg := idx("--tmpfs " + filepath.Join(h, ".config"))
	idx("--ro-bind " + os.DevNull + " " + filepath.Join(h, ".netrc"))
	cfgGit := idx("--ro-bind " + filepath.Join(h, ".config", "git") + " " + filepath.Join(h, ".config", "git"))
	tmp := idx("--bind " + p.TempDirs[0] + " " + p.TempDirs[0])
	ws := idx("--bind " + p.Workspace + " " + p.Workspace)
	mcpCfg := idx("--ro-bind " + filepath.Join(p.Workspace, ".mcp.json") + " " + filepath.Join(p.Workspace, ".mcp.json"))
	env := idx("--ro-bind " + os.DevNull + " " + filepath.Join(p.Workspace, ".env"))
	if strings.Contains(joined, filepath.Join(h, ".gitconfig")) {
		t.Errorf("allowlisted .gitconfig must not be masked:\n%s", joined)
	}
	if !(root < ssh && cfg < cfgGit && cfgGit < tmp && tmp < ws && ws < mcpCfg && ws < env) {
		t.Errorf("mount order wrong (later mounts shadow earlier ones):\n%s", joined)
	}
}

// TestInProcessToolsRejectIgnoredSecrets covers the layer that never reaches the
// OS sandbox: read_file, edit_file, write_file and shell redirections.
func TestInProcessToolsRejectIgnoredSecrets(t *testing.T) {
	p := fakePolicy(t)
	runGit(t, p.Workspace, "init", "-q")
	mustWrite(t, filepath.Join(p.Workspace, ".gitignore"), ".env\n")
	mustWrite(t, filepath.Join(p.Workspace, ".env"), "KEY=secret\n")
	mustWrite(t, filepath.Join(p.Workspace, ".env.example"), "KEY=\n")

	sb, err := Open(p.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()
	sb.policy = p

	if err := sb.policy.rejectSecretPath(".env"); err == nil {
		t.Fatal("policy must reject .env")
	}

	tools := fileTools(t, sb)
	callTool := func(name string, args map[string]any) (map[string]any, error) {
		t.Helper()
		return invokeTool(t, findTool(t, tools, name), args)
	}
	for _, path := range []string{".env", ".ENV"} {
		if out, err := callTool("read_file", map[string]any{"path": path}); err == nil {
			t.Errorf("read_file %s must fail, got %v", path, out)
		}
	}
	if _, err := callTool("read_file", map[string]any{"path": ".env.example"}); err != nil {
		t.Errorf("read_file .env.example: %v", err)
	}
	if _, err := callTool("write_file", map[string]any{"path": ".env", "content": "KEY=overwritten\n"}); err == nil {
		t.Error("write_file must reject ignored .env")
	}

	// A symlink must not expose the secret under another name.
	if trySymlink(t, ".env", filepath.Join(p.Workspace, "link")) {
		if _, err := callTool("read_file", map[string]any{"path": "link"}); err == nil {
			t.Error("read_file through a symlink to .env must fail")
		}
		res, err := runHybridShell(t.Context(), sb.dir, sb.root, sb.policy, map[string]bool{}, "read -r l < link; echo \"$l\"")
		if err == nil || strings.Contains(res.Stdout, "secret") {
			t.Errorf("shell redirect through a symlink to .env must fail: stdout %q err %v", res.Stdout, err)
		}
	}
	if _, err := sb.EditFile(EditFileArgs{Path: ".env", OldText: "KEY", NewText: "X"}); err == nil {
		t.Error("edit_file must reject ignored .env")
	}
	if _, err := sb.EditFile(EditFileArgs{Path: ".env.example", OldText: "KEY", NewText: "KEY2"}); err != nil {
		t.Errorf("edit_file on .env.example: %v", err)
	}

	res, err := runHybridShell(t.Context(), sb.dir, sb.root, sb.policy, map[string]bool{}, "read -r line < .env; echo \"$line\"")
	if err == nil || strings.Contains(res.Stdout, "secret") {
		t.Errorf("shell redirect from .env must fail: stdout %q err %v", res.Stdout, err)
	}
	res, err = runHybridShell(t.Context(), sb.dir, sb.root, sb.policy, map[string]bool{}, "read -r line < .env.example; echo \"$line\"")
	if err != nil || !strings.Contains(res.Stdout, "KEY2=") {
		t.Errorf("shell redirect from .env.example: stdout %q err %v", res.Stdout, err)
	}
}

// TestGitIgnoredDisablesFsmonitor guards the host git call: it runs outside the
// sandbox on a .git/config that sandboxed commands can rewrite.
func TestGitIgnoredDisablesFsmonitor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell script")
	}
	p := fakePolicy(t)
	runGit(t, p.Workspace, "init", "-q")
	marker := filepath.Join(p.TempDirs[0], "fsmonitor-ran")
	script := filepath.Join(p.TempDirs[0], "monitor.sh")
	mustWrite(t, script, "#!/bin/sh\ntouch "+marker+"\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, p.Workspace, "config", "core.fsmonitor", script)
	mustWrite(t, filepath.Join(p.Workspace, ".env"), "KEY=1")

	if _, isRepo := gitIgnored(p.Workspace, []string{".env"}); !isRepo {
		t.Fatal("expected a repository")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("host git ran the workspace's core.fsmonitor program")
	}
}

// TestInitialSecretsSurviveGitignoreRewrite: a sandboxed command can rewrite
// .gitignore, so secrets ignored when the sandbox opened must stay blocked.
func TestInitialSecretsSurviveGitignoreRewrite(t *testing.T) {
	p := fakePolicy(t)
	runGit(t, p.Workspace, "init", "-q")
	mustWrite(t, filepath.Join(p.Workspace, ".gitignore"), ".env\n")
	mustWrite(t, filepath.Join(p.Workspace, ".env"), "KEY=secret\n")
	if err := p.snapshotSecrets(); err != nil {
		t.Fatal(err)
	}

	sb, err := Open(p.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()
	sb.policy = p

	res, err := runHybridShell(t.Context(), sb.dir, sb.root, sb.policy, map[string]bool{}, "echo '# nothing' > .gitignore; read -r l < .env; echo \"$l\"")
	if err == nil || strings.Contains(res.Stdout, "secret") {
		t.Errorf("rewriting .gitignore must not unblock .env: stdout %q err %v", res.Stdout, err)
	}
	for _, rel := range []string{".env", ".ENV"} {
		if err := p.rejectSecretPath(rel); err == nil {
			t.Errorf("%s must stay blocked after .gitignore rewrite", rel)
		}
	}
	got, err := p.blockedSecrets()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != filepath.Join(p.Workspace, ".env") {
		t.Errorf("blockedSecrets after rewrite = %v, want the initial .env", got)
	}
}

// TestInProcessToolsProtectMCPConfig: .mcp.json stays readable, but no
// in-process path may write it, including one that creates it through a link.
func TestInProcessToolsProtectMCPConfig(t *testing.T) {
	p := fakePolicy(t)
	sb, err := Open(p.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()
	sb.policy = p
	tools := fileTools(t, sb)
	call := func(name string, args map[string]any) error {
		t.Helper()
		_, err := invokeTool(t, findTool(t, tools, name), args)
		return err
	}
	shell := func(cmd string) error {
		t.Helper()
		_, err := runHybridShell(t.Context(), sb.dir, sb.root, sb.policy, map[string]bool{}, cmd)
		return err
	}

	// Absent: creating it, in any case or through a dangling link, is refused.
	hasLink := trySymlink(t, ".mcp.json", filepath.Join(p.Workspace, "dangling"))
	paths := []string{".mcp.json", ".MCP.json", "./.mcp.json"}
	if hasLink {
		paths = append(paths, "dangling")
	}
	for _, path := range paths {
		if err := call("write_file", map[string]any{"path": path, "content": "{}"}); err == nil {
			t.Errorf("write_file %s must fail", path)
		}
	}
	if hasLink {
		if err := shell("echo '{}' > dangling"); err == nil {
			t.Error("shell redirect through a dangling link to .mcp.json must fail")
		}
	}
	if _, err := os.Lstat(filepath.Join(p.Workspace, ".mcp.json")); err == nil {
		t.Fatal(".mcp.json was created")
	}

	// Present: readable, but not writable or editable.
	mustWrite(t, filepath.Join(p.Workspace, ".mcp.json"), "{\"mcpServers\":{}}\n")
	if err := call("read_file", map[string]any{"path": ".mcp.json"}); err != nil {
		t.Errorf("read_file .mcp.json: %v", err)
	}
	if err := shell("read -r l < .mcp.json"); err != nil {
		t.Errorf("shell read .mcp.json: %v", err)
	}
	if _, err := sb.EditFile(EditFileArgs{Path: ".mcp.json", OldText: "{}", NewText: `{"x":1}`}); err == nil {
		t.Error("edit_file .mcp.json must fail")
	}
	if err := shell("echo x >> .mcp.json"); err == nil {
		t.Error("shell append to .mcp.json must fail")
	}
	if got, _ := os.ReadFile(filepath.Join(p.Workspace, ".mcp.json")); string(got) != "{\"mcpServers\":{}}\n" {
		t.Errorf(".mcp.json changed: %q", got)
	}
	// Other files keep working.
	if err := call("write_file", map[string]any{"path": "notes.json", "content": "{}"}); err != nil {
		t.Errorf("write_file notes.json: %v", err)
	}
}
