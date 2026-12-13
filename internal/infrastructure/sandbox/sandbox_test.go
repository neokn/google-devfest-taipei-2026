package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolconfirmation"
)

type runnableTool interface {
	Run(ctx adkagent.Context, args any) (map[string]any, error)
}

type stubAgentContext struct {
	adkagent.Context
	ctx context.Context
}

func newStubAgentContext() adkagent.Context {
	return stubAgentContext{ctx: context.Background()}
}

func (s stubAgentContext) Deadline() (time.Time, bool) { return s.ctx.Deadline() }
func (s stubAgentContext) Done() <-chan struct{}       { return s.ctx.Done() }
func (s stubAgentContext) Err() error                  { return s.ctx.Err() }
func (s stubAgentContext) Value(key any) any           { return s.ctx.Value(key) }
func (s stubAgentContext) ToolConfirmation() *toolconfirmation.ToolConfirmation {
	return nil
}

func invokeTool(t *testing.T, tl tool.Tool, args map[string]any) (map[string]any, error) {
	t.Helper()
	rt, ok := tl.(runnableTool)
	if !ok {
		t.Fatalf("tool %q (%T) does not implement runnableTool", tl.Name(), tl)
	}
	return rt.Run(newStubAgentContext(), args)
}

func findTool(t *testing.T, tools []tool.Tool, name string) tool.Tool {
	t.Helper()
	for _, tl := range tools {
		if tl.Name() == name {
			return tl
		}
	}
	t.Fatalf("tool %q not found", name)
	return nil
}

func openSandbox(t *testing.T, workDir string) *Sandbox {
	t.Helper()
	sb, err := Open(workDir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = sb.Close() })
	return sb
}

func fileTools(t *testing.T, sb *Sandbox) []tool.Tool {
	t.Helper()
	tools, err := sb.FileTools()
	if err != nil {
		t.Fatalf("FileTools failed: %v", err)
	}
	return tools
}

func shellTool(t *testing.T, sb *Sandbox, allowedBins map[string]bool) tool.Tool {
	t.Helper()
	shTool, err := sb.ShellTool(allowedBins)
	if err != nil {
		t.Fatalf("ShellTool failed: %v", err)
	}
	return shTool
}

func TestSandboxFileTools_NormalReadWriteAndSubdirs(t *testing.T) {
	workDir := t.TempDir()
	tools := fileTools(t, openSandbox(t, workDir))

	readTool := findTool(t, tools, "read_file")
	writeTool := findTool(t, tools, "write_file")

	writeRes, err := invokeTool(t, writeTool, map[string]any{
		"path":    "nested/deep/hello.txt",
		"content": "hello sandbox\n",
	})
	if err != nil {
		t.Fatalf("write_file failed: %v", err)
	}
	if writeRes["path"] != "nested/deep/hello.txt" {
		t.Fatalf("unexpected write_file path: %v", writeRes["path"])
	}

	readRes, err := invokeTool(t, readTool, map[string]any{
		"path": "nested/deep/hello.txt",
	})
	if err != nil {
		t.Fatalf("read_file failed: %v", err)
	}
	if readRes["content"] != "hello sandbox\n" {
		t.Fatalf("unexpected read_file content: %q", readRes["content"])
	}
}

func TestSandboxFileTools_RejectTraversalAbsoluteAndSymlink(t *testing.T) {
	outsideDir := t.TempDir()
	secretPath := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Put workDir as a sibling/child so ../outside.txt is a real relative traversal target.
	parentDir := t.TempDir()
	outsideSibling := filepath.Join(parentDir, "outside.txt")
	if err := os.WriteFile(outsideSibling, []byte("sibling-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(parentDir, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Symlink inside workDir pointing outside.
	hasLinks := trySymlink(t, secretPath, filepath.Join(workDir, "link.txt")) &&
		trySymlink(t, outsideDir, filepath.Join(workDir, "out_dir"))

	tools := fileTools(t, openSandbox(t, workDir))

	readTool := findTool(t, tools, "read_file")
	writeTool := findTool(t, tools, "write_file")

	badPaths := []string{
		"../outside.txt",
		secretPath,
	}
	if hasLinks {
		badPaths = append(badPaths, "link.txt", "out_dir/secret.txt")
	}
	for _, p := range badPaths {
		if _, err := invokeTool(t, readTool, map[string]any{"path": p}); err == nil {
			t.Errorf("read_file unexpectedly succeeded for %q", p)
		}
		if _, err := invokeTool(t, writeTool, map[string]any{"path": p, "content": "pwned"}); err == nil {
			t.Errorf("write_file unexpectedly succeeded for %q", p)
		}
	}

	if hasLinks {
		if _, err := invokeTool(t, writeTool, map[string]any{
			"path":    "out_dir/new_escape.txt",
			"content": "pwned",
		}); err == nil {
			t.Error("write_file unexpectedly succeeded through symlinked directory")
		}
	}

	// Verify outside files remain intact.
	if got, err := os.ReadFile(secretPath); err != nil || string(got) != "top-secret" {
		t.Fatalf("outside secret.txt tampered: got=%q err=%v", string(got), err)
	}
	if got, err := os.ReadFile(outsideSibling); err != nil || string(got) != "sibling-secret" {
		t.Fatalf("outside sibling tampered: got=%q err=%v", string(got), err)
	}
}

func TestHybridShell_RedirectsPipelinesAndGlobbing(t *testing.T) {
	workDir := t.TempDir()
	shTool := shellTool(t, openSandbox(t, workDir), map[string]bool{
		"sort": true,
	})

	// Test shell builtins, redirects (>, >>, <), subdirectories, globbing, and pipeline.
	res, err := invokeTool(t, shTool, map[string]any{
		"command": `echo "first" > sub/data.txt && echo "second" >> sub/data.txt && cd sub && for f in *.txt; do echo "file:$f"; done && while read line; do echo "row:$line"; done < data.txt`,
	})
	if err != nil {
		t.Fatalf("shell redirect/glob command failed: %v (res=%v)", err, res)
	}
	stdout, _ := res["stdout"].(string)
	for _, want := range []string{"file:data.txt", "row:first", "row:second"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}

	// Test pipeline across builtins + allowlisted external binary.
	pipeRes, err := invokeTool(t, shTool, map[string]any{
		"command": `printf "cherry\napple\nbanana\n" | sort`,
	})
	if err != nil {
		t.Fatalf("shell pipeline with allowlisted binary failed: %v (res=%v)", err, pipeRes)
	}
	gotPipe, _ := pipeRes["stdout"].(string)
	gotPipe = strings.ReplaceAll(gotPipe, "\r\n", "\n")
	if strings.TrimSpace(gotPipe) != "apple\nbanana\ncherry" {
		t.Fatalf("unexpected pipeline output: %q", gotPipe)
	}
}

func TestHybridShell_RejectsEscapeCdAndRedirects(t *testing.T) {
	parentDir := t.TempDir()
	outsideFile := filepath.Join(parentDir, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret-data\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(parentDir, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hasLinks := trySymlink(t, outsideFile, filepath.Join(workDir, "sym.txt")) &&
		trySymlink(t, parentDir, filepath.Join(workDir, "symdir"))

	shTool := shellTool(t, openSandbox(t, workDir), map[string]bool{})

	escapeCmds := []struct {
		name string
		cmd  string
	}{
		{"cd_parent", "cd .."},
		{"cd_outside_abs", "cd " + parentDir},
		{"redirect_write_parent", "echo pwned > ../escape_write.txt"},
		{"redirect_write_abs", "echo pwned > " + filepath.Join(parentDir, "abs_escape.txt")},
		{"redirect_read_parent", "read line < ../outside.txt"},
		{"redirect_read_abs", "read line < " + outsideFile},
	}
	if hasLinks {
		escapeCmds = append(escapeCmds,
			struct {
				name string
				cmd  string
			}{"cd_symlink_dir", "cd symdir"},
			struct {
				name string
				cmd  string
			}{"redirect_write_symlink", "echo pwned > sym.txt"},
			struct {
				name string
				cmd  string
			}{"redirect_read_symlink", "read line < sym.txt"},
		)
	}

	for _, tc := range escapeCmds {
		t.Run(tc.name, func(t *testing.T) {
			res, err := invokeTool(t, shTool, map[string]any{"command": tc.cmd})
			if err == nil {
				t.Fatalf("command %q unexpectedly succeeded: res=%v", tc.cmd, res)
			}
		})
	}

	if _, err := os.Stat(filepath.Join(parentDir, "escape_write.txt")); !os.IsNotExist(err) {
		t.Fatal("escape_write.txt was created outside sandbox")
	}
	if _, err := os.Stat(filepath.Join(parentDir, "abs_escape.txt")); !os.IsNotExist(err) {
		t.Fatal("abs_escape.txt was created outside sandbox")
	}
	if got, err := os.ReadFile(outsideFile); err != nil || string(got) != "secret-data\n" {
		t.Fatalf("outside.txt was modified: got=%q err=%v", string(got), err)
	}
}

func TestHybridShell_AllowlistAndSensitiveEnvFiltered(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "secret-gemini-value-12345")
	t.Setenv("GOOGLE_API_KEY", "secret-google-value-67890")
	t.Setenv("SANDBOX_SAFE_TEST_VAR", "visible-value")

	envBin, envCmd := "env", "env"
	if runtime.GOOS == "windows" {
		envBin, envCmd = "cmd", "cmd /c set"
	}

	workDir := t.TempDir()
	shTool := shellTool(t, openSandbox(t, workDir), map[string]bool{
		envBin: true,
	})

	// Disallowed commands must be rejected.
	for _, cmd := range []string{"uname -a", "id", "/usr/bin/env", "./env"} {
		if res, err := invokeTool(t, shTool, map[string]any{"command": cmd}); err == nil {
			t.Fatalf("disallowed command %q unexpectedly succeeded: res=%v", cmd, res)
		}
	}

	// Shell interpreter itself must not expose sensitive keys.
	builtinRes, err := invokeTool(t, shTool, map[string]any{
		"command": `echo "G=$GEMINI_API_KEY A=$GOOGLE_API_KEY S=$SANDBOX_SAFE_TEST_VAR"`,
	})
	if err != nil {
		t.Fatalf("builtin env check failed: %v", err)
	}
	builtinOut, _ := builtinRes["stdout"].(string)
	if strings.Contains(builtinOut, "secret-gemini-value") || strings.Contains(builtinOut, "secret-google-value") {
		t.Fatalf("sensitive env leaked to shell: %q", builtinOut)
	}
	if !strings.Contains(builtinOut, "S=visible-value") {
		t.Fatalf("safe env missing in shell: %q", builtinOut)
	}

	// External child process (allowlisted env command) must not receive GEMINI_API_KEY / GOOGLE_API_KEY.
	childRes, err := invokeTool(t, shTool, map[string]any{
		"command": envCmd,
	})
	if err != nil {
		t.Fatalf("allowlisted env command failed: %v (res=%v)", err, childRes)
	}
	childOut, _ := childRes["stdout"].(string)
	if strings.Contains(childOut, "GEMINI_API_KEY") || strings.Contains(childOut, "secret-gemini-value") {
		t.Fatalf("GEMINI_API_KEY leaked to child process:\n%s", childOut)
	}
	if strings.Contains(childOut, "GOOGLE_API_KEY") || strings.Contains(childOut, "secret-google-value") {
		t.Fatalf("GOOGLE_API_KEY leaked to child process:\n%s", childOut)
	}
	if !strings.Contains(childOut, "SANDBOX_SAFE_TEST_VAR=visible-value") {
		t.Fatalf("expected safe env var in child process:\n%s", childOut)
	}
}

func TestSandbox_OpenDirRootAndIdempotentClose(t *testing.T) {
	dir := t.TempDir()
	wantDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}

	sb, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if sb.Dir() != wantDir {
		t.Fatalf("Dir() = %q, want real path %q", sb.Dir(), wantDir)
	}
	if sb.Root() == nil {
		t.Fatal("Root() is nil")
	}
	if _, err := sb.Root().Stat("."); err != nil {
		t.Fatalf("Root().Stat(.) failed on open sandbox: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	tools := fileTools(t, sb)
	readTool := findTool(t, tools, "read_file")
	shTool := shellTool(t, sb, map[string]bool{})
	if _, err := invokeTool(t, readTool, map[string]any{"path": "f.txt"}); err != nil {
		t.Fatalf("read_file failed on open sandbox: %v", err)
	}

	if err := sb.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := sb.Close(); err != nil {
		t.Fatalf("second Close should be a no-op, got: %v", err)
	}
	if _, err := sb.Root().Stat("."); err == nil {
		t.Fatal("Root() still usable after Close")
	}
	// The tools share the one root, so closing it once disables all of them.
	if _, err := invokeTool(t, readTool, map[string]any{"path": "f.txt"}); err == nil {
		t.Fatal("read_file still works after Close")
	}
	if _, err := invokeTool(t, shTool, map[string]any{"command": "echo x > g.txt"}); err == nil {
		t.Fatal("run_shell write still works after Close")
	}

	if _, err := Open(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("Open on a missing directory unexpectedly succeeded")
	}
}

func TestSandboxFileTools_WriteBytesDiskContentAndEscapeNotCreated(t *testing.T) {
	parentDir := t.TempDir()
	workDir := filepath.Join(parentDir, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tools := fileTools(t, openSandbox(t, workDir))
	writeTool := findTool(t, tools, "write_file")

	const content = "hello\n"
	res, err := invokeTool(t, writeTool, map[string]any{
		"path":    "nested/hello.txt",
		"content": content,
	})
	if err != nil {
		t.Fatalf("write_file failed: %v", err)
	}
	if got, ok := res["bytes"].(float64); !ok || int(got) != len(content) {
		t.Fatalf("write_file bytes = %v (%T), want %d", res["bytes"], res["bytes"], len(content))
	}
	got, err := os.ReadFile(filepath.Join(workDir, "nested", "hello.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != content {
		t.Fatalf("unexpected file content on disk: %q", string(got))
	}

	if _, err := invokeTool(t, writeTool, map[string]any{
		"path":    "../escape.txt",
		"content": "nope",
	}); err == nil {
		t.Fatal("write_file unexpectedly succeeded for ../escape.txt")
	}
	if _, err := os.Stat(filepath.Join(parentDir, "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("escape.txt was created outside the sandbox (stat err=%v)", err)
	}
}

func TestSandboxFileTools_WriteFileRejectsGitPaths(t *testing.T) {
	workDir := t.TempDir()
	tools := fileTools(t, openSandbox(t, workDir))
	writeTool := findTool(t, tools, "write_file")

	for _, p := range []string{
		".git",
		".git/config",
		".git/hooks/pre-commit",
		"./.git/config",
		"sub/../.git/config",
	} {
		if _, err := invokeTool(t, writeTool, map[string]any{"path": p, "content": "nope"}); err == nil {
			t.Errorf("write_file unexpectedly succeeded for %q", p)
		}
	}
	// The guard runs before MkdirAll, so a rejected write must not even create .git.
	if _, err := os.Lstat(filepath.Join(workDir, ".git")); !os.IsNotExist(err) {
		t.Fatalf(".git was created by a rejected write (stat err=%v)", err)
	}

	// Look-alike names are not .git and stay writable.
	for _, p := range []string{".gitignore", ".github/workflows/ci.yml"} {
		if _, err := invokeTool(t, writeTool, map[string]any{"path": p, "content": "ok"}); err != nil {
			t.Errorf("write_file rejected non-.git path %q: %v", p, err)
		}
	}
}

func TestSandboxFileTools_ReadFileTruncatesLargeFiles(t *testing.T) {
	workDir := t.TempDir()
	tools := fileTools(t, openSandbox(t, workDir))
	readTool := findTool(t, tools, "read_file")

	const suffix = "\n... (truncated)"
	cases := []struct {
		name    string
		size    int
		wantLen int
		wantCut bool
	}{
		{"small", 10, 10, false},
		{"exactly_limit", 16 * 1024, 16 * 1024, false},
		{"one_over_limit", 16*1024 + 1, 16*1024 + len(suffix), true},
		{"large", 20 * 1024, 16*1024 + len(suffix), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name := tc.name + ".txt"
			if err := os.WriteFile(filepath.Join(workDir, name), []byte(strings.Repeat("a", tc.size)), 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := invokeTool(t, readTool, map[string]any{"path": name})
			if err != nil {
				t.Fatalf("read_file failed: %v", err)
			}
			content, _ := res["content"].(string)
			if len(content) != tc.wantLen {
				t.Fatalf("content length = %d, want %d", len(content), tc.wantLen)
			}
			if strings.HasSuffix(content, "... (truncated)") != tc.wantCut {
				t.Fatalf("truncated marker present = %v, want %v", !tc.wantCut, tc.wantCut)
			}
		})
	}
}

func TestHybridShell_RejectsGitWrites(t *testing.T) {
	workDir := t.TempDir()
	hooksDir := filepath.Join(workDir, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sb := openSandbox(t, workDir)
	shTool := shellTool(t, sb, map[string]bool{})

	writeCmds := []struct {
		name string
		cmd  string
		file string
	}{
		{"create", "echo x > .git/hooks/x", "x"},
		{"append", "echo x >> .git/hooks/x", "x"},
		{"relative_after_cd", "cd .git/hooks && echo x > y", "y"},
		{"dotdot_normalized", "echo x > sub/../.git/hooks/z", "z"},
		{"absolute", "echo x > " + filepath.Join(sb.Dir(), ".git", "hooks", "w"), "w"},
	}
	for _, tc := range writeCmds {
		t.Run(tc.name, func(t *testing.T) {
			if res, err := invokeTool(t, shTool, map[string]any{"command": tc.cmd}); err == nil {
				t.Fatalf("command %q unexpectedly succeeded: res=%v", tc.cmd, res)
			}
			if _, err := os.Lstat(filepath.Join(hooksDir, tc.file)); !os.IsNotExist(err) {
				t.Fatalf(".git/hooks/%s exists after rejected write (stat err=%v)", tc.file, err)
			}
		})
	}
	if entries, err := os.ReadDir(hooksDir); err != nil || len(entries) != 0 {
		t.Fatalf(".git/hooks should stay empty: entries=%v err=%v", entries, err)
	}

	// Reads under .git are not modifications and keep working.
	res, err := invokeTool(t, shTool, map[string]any{
		"command": `read line < .git/HEAD && echo "head:$line"`,
	})
	if err != nil {
		t.Fatalf("reading .git/HEAD through the shell failed: %v (res=%v)", err, res)
	}
	if out, _ := res["stdout"].(string); !strings.Contains(out, "head:ref: refs/heads/main") {
		t.Fatalf("unexpected stdout: %q", out)
	}

	// Look-alike names are not .git and stay writable.
	if res, err := invokeTool(t, shTool, map[string]any{"command": "echo x > .gitignore"}); err != nil {
		t.Fatalf("writing .gitignore through the shell failed: %v (res=%v)", err, res)
	}
}

func TestWithGoBuildCache(t *testing.T) {
	p := fakePolicy(t)
	def := "GOCACHE=" + filepath.Join(p.TempDirs[0], goBuildCacheDir)
	cases := []struct {
		name string
		p    Policy
		env  []string
		want []string
	}{
		{"unset", p, []string{"A=1"}, []string{"A=1", def}},
		{"default location replaced", p, []string{"GOCACHE=" + filepath.Join(p.Home, "go-build"), "A=1"}, []string{"A=1", def}},
		{"empty replaced", p, []string{"GOCACHE=", "A=1"}, []string{"A=1", def}},
		{"relative replaced", p, []string{"GOCACHE=cache"}, []string{def}},
		{"outside lookalike replaced", p, []string{"GOCACHE=" + p.Workspace + "-other"}, []string{def}},
		{"in workspace kept", p, []string{"GOCACHE=" + filepath.Join(p.Workspace, ".cache")}, []string{"GOCACHE=" + filepath.Join(p.Workspace, ".cache")}},
		{"in temp dir kept", p, []string{"A=1", "GOCACHE=" + filepath.Join(p.TempDirs[0], "mine")}, []string{"A=1", "GOCACHE=" + filepath.Join(p.TempDirs[0], "mine")}},
		{"no temp dirs", Policy{Workspace: p.Workspace}, []string{"GOCACHE=" + filepath.Join(p.Home, "go-build")}, []string{"GOCACHE=" + filepath.Join(p.Home, "go-build")}},
	}
	for _, c := range cases {
		got := withGoBuildCache(c.p, append([]string(nil), c.env...))
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
