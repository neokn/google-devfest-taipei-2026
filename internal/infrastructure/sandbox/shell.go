package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/interp"
	"mvdan.cc/sh/v3/syntax"
)

const defaultShellTimeout = 30 * time.Second

// writeFlags are the os.OpenFile flag bits that make an open a modification.
const writeFlags = os.O_CREATE | os.O_WRONLY | os.O_RDWR | os.O_APPEND | os.O_TRUNC

// ShellArgs is the JSON schema input for run_shell.
type ShellArgs struct {
	Command string `json:"command" jsonschema:"Shell command to execute inside the sandboxed workspace."`
}

// ShellResult is the JSON output for run_shell.
type ShellResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
}

// syncBuffer is a goroutine-safe bytes.Buffer for concurrent pipeline stdout/stderr writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var sensitiveEnvPrefixes = []string{
	"GEMINI_",
	"GOOGLE_API_",
	"GOOGLE_APPLICATION_CREDENTIALS",
	"OPENAI_",
	"ANTHROPIC_",
	"AWS_SECRET",
	"AWS_SESSION_TOKEN",
	"GITHUB_TOKEN",
	"GH_TOKEN",
}

func isSensitiveEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, prefix := range sensitiveEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

// filterSafeEnv returns os.Environ() with sensitive API keys and credential variables removed.
func filterSafeEnv() []string {
	raw := os.Environ()
	safe := make([]string, 0, len(raw))
	for _, kv := range raw {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if isSensitiveEnvKey(key) {
			continue
		}
		safe = append(safe, kv)
	}
	return safe
}

// goBuildCacheDir is the directory, inside the first Policy temp dir, that
// holds the Go build cache of sandboxed commands.
const goBuildCacheDir = "goost-gocache"

// withGoBuildCache returns env with GOCACHE somewhere sandboxed commands can
// write. On macOS Go's default (~/Library/Caches/go-build) lies outside the
// Workspace and TempDirs, so go build and go test fail as soon as they add a
// cache entry. A GOCACHE the command already set inside one of those writable
// roots is kept; any other is replaced by a fixed directory in the first temp
// dir. Where that temp dir is persistent (macOS: the per-user $TMPDIR) every
// call shares one cache; where it is not (Linux bwrap mounts a fresh /tmp per
// command) the cache is writable but starts cold each time. Without temp dirs
// env is returned unchanged.
//
// Only GOCACHE is redirected. Reading modules from the default GOMODCACHE
// (~/go/pkg/mod) needs no write access; fetching a missing module or toolchain
// does, and still fails inside the sandbox.
func withGoBuildCache(policy Policy, env []string) []string {
	if len(policy.TempDirs) == 0 {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if envNameEqual(name, "GOCACHE") {
			if inWritableRoot(policy, value) {
				return env
			}
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GOCACHE="+filepath.Join(policy.TempDirs[0], goBuildCacheDir))
}

// envNameEqual compares environment variable names the way the host does:
// case-insensitively on Windows only.
func envNameEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// inWritableRoot reports whether the absolute path p lies in the Workspace or
// one of the TempDirs, the only places sandboxed commands may write.
func inWritableRoot(policy Policy, p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	for _, root := range append([]string{policy.Workspace}, policy.TempDirs...) {
		if rel, err := filepath.Rel(root, filepath.Clean(p)); err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

// toLocalRel resolves targetPath against realDir and verifies the result stays strictly
// inside realDir, rejecting "..", external absolute paths, and Windows reserved device names.
func toLocalRel(realDir, targetPath string) (string, error) {
	if targetPath == "" {
		return "", fmt.Errorf("empty path")
	}
	cleaned := filepath.Clean(targetPath)
	if !filepath.IsAbs(cleaned) {
		cleaned = filepath.Join(realDir, cleaned)
	}
	rel, err := filepath.Rel(realDir, cleaned)
	if err != nil {
		return "", fmt.Errorf("path %q outside sandbox: %w", targetPath, err)
	}
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("path %q escapes sandbox", targetPath)
	}
	return rel, nil
}

func normalizeBinName(arg0 string) (string, error) {
	if arg0 == "" {
		return "", fmt.Errorf("empty command")
	}
	if strings.ContainsAny(arg0, `/\`) {
		return "", fmt.Errorf("path-qualified command %q is not allowed", arg0)
	}
	name := arg0
	if len(name) > 4 && strings.EqualFold(name[len(name)-4:], ".exe") {
		name = name[:len(name)-4]
	}
	return name, nil
}

// ShellTool creates the run_shell ADK tool with two layers of defense:
//  1. In-memory shell interpretation (mvdan.cc/sh/v3) routing all shell I/O, redirects,
//     cd, and globbing through the sandbox's os.Root.
//  2. Allowlisted external binary execution confined by the host OS native sandbox
//     (macOS sandbox-exec, Windows AppContainer, Linux bwrap) to the Policy:
//     read anywhere except home dot paths, write only the workspace and temp.
func (s *Sandbox) ShellTool(allowedBins map[string]bool) (tool.Tool, error) {
	bins := make(map[string]bool, len(allowedBins))
	for k, v := range allowedBins {
		if v {
			bins[k] = true
		}
	}

	shTool, err := functiontool.New(functiontool.Config{
		Name:        "run_shell",
		Description: "Run a shell command in the workspace directory. Commands may read files outside the workspace (except home dot directories such as ~/.ssh and workspace .env files) but may write only inside the workspace and temp directories.",
	}, func(ctx adkagent.Context, args ShellArgs) (ShellResult, error) {
		return runHybridShell(ctx, s.dir, s.root, s.policy, bins, args.Command)
	})
	if err != nil {
		return nil, fmt.Errorf("create run_shell tool: %w", err)
	}
	return shTool, nil
}

func runHybridShell(
	parentCtx context.Context,
	realDir string,
	root *os.Root,
	policy Policy,
	allowedBins map[string]bool,
	command string,
) (ShellResult, error) {
	if strings.TrimSpace(command) == "" {
		return ShellResult{}, fmt.Errorf("command is required")
	}

	prog, err := syntax.NewParser().Parse(strings.NewReader(command), "sandbox")
	if err != nil {
		return ShellResult{}, fmt.Errorf("parse shell command: %w", err)
	}

	ctx, cancel := context.WithTimeout(parentCtx, defaultShellTimeout)
	defer cancel()

	var stdout, stderr syncBuffer

	openHandler := func(hctx context.Context, p string, flag int, perm os.FileMode) (io.ReadWriteCloser, error) {
		if p == "/dev/null" {
			return os.OpenFile(os.DevNull, flag, perm)
		}
		hc := interp.HandlerCtx(hctx)
		target := p
		if !filepath.IsAbs(target) {
			target = filepath.Join(hc.Dir, target)
		}
		rel, err := toLocalRel(realDir, target)
		if err != nil {
			return nil, err
		}
		if err := policy.rejectSecretPath(rel); err != nil {
			return nil, err
		}
		if flag&writeFlags != 0 {
			if err := rejectGitPath(rel); err != nil {
				return nil, err
			}
			if err := policy.rejectProtectedWrite(rel); err != nil {
				return nil, err
			}
		}
		if flag&(os.O_CREATE|os.O_WRONLY|os.O_RDWR) != 0 {
			if dir := filepath.Dir(rel); dir != "." && dir != "" {
				if mkErr := root.MkdirAll(dir, 0o755); mkErr != nil {
					return nil, mkErr
				}
			}
		}
		return root.OpenFile(rel, flag, perm)
	}

	statHandler := func(_ context.Context, name string, followSymlinks bool) (fs.FileInfo, error) {
		rel, err := toLocalRel(realDir, name)
		if err != nil {
			return nil, err
		}
		if followSymlinks {
			return root.Stat(rel)
		}
		return root.Lstat(rel)
	}

	readDirHandler := func(hctx context.Context, p string) ([]fs.DirEntry, error) {
		hc := interp.HandlerCtx(hctx)
		target := p
		if target == "" {
			target = hc.Dir
		} else if !filepath.IsAbs(target) {
			target = filepath.Join(hc.Dir, target)
		}
		rel, err := toLocalRel(realDir, target)
		if err != nil {
			return nil, err
		}
		fsPath := path.Clean(filepath.ToSlash(rel))
		return fs.ReadDir(root.FS(), fsPath)
	}

	execMiddleware := func(_ interp.ExecHandlerFunc) interp.ExecHandlerFunc {
		return func(hctx context.Context, cmdArgs []string) error {
			if len(cmdArgs) == 0 {
				return fmt.Errorf("empty command")
			}
			hc := interp.HandlerCtx(hctx)

			binName, err := normalizeBinName(cmdArgs[0])
			if err != nil {
				fmt.Fprintf(hc.Stderr, "sandbox denied: %v\n", err)
				return err
			}
			if !allowedBins[binName] {
				denyErr := fmt.Errorf("command %q is not in allowedBins", binName)
				fmt.Fprintf(hc.Stderr, "sandbox denied: %v\n", denyErr)
				return denyErr
			}

			relDir, err := toLocalRel(realDir, hc.Dir)
			if err != nil {
				fmt.Fprintf(hc.Stderr, "sandbox denied: %v\n", err)
				return err
			}
			if _, err := root.Stat(relDir); err != nil {
				fmt.Fprintf(hc.Stderr, "sandbox denied: working directory invalid: %v\n", err)
				return err
			}

			var envList []string
			for name, vr := range hc.Env.Each {
				if !vr.Exported || !vr.IsSet() {
					continue
				}
				if isSensitiveEnvKey(name) {
					continue
				}
				envList = append(envList, name+"="+vr.String())
			}

			// Normalize cmdArgs[0] to the allowlisted binary name.
			execArgs := make([]string, len(cmdArgs))
			copy(execArgs, cmdArgs)
			execArgs[0] = binName

			envList = withGoBuildCache(policy, envList)

			return execSandboxedBinary(hctx, policy, hc.Dir, envList, execArgs, hc.Stdin, hc.Stdout, hc.Stderr)
		}
	}

	runner, err := interp.New(
		interp.Dir(realDir),
		interp.Env(expand.ListEnviron(filterSafeEnv()...)),
		interp.StdIO(nil, &stdout, &stderr),
		interp.OpenHandler(openHandler),
		interp.StatHandler(statHandler),
		interp.ReadDirHandler2(readDirHandler),
		interp.ExecHandlers(execMiddleware),
	)
	if err != nil {
		return ShellResult{}, fmt.Errorf("create shell runner: %w", err)
	}

	runErr := runner.Run(ctx, prog)
	res := ShellResult{
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}
	if runErr != nil {
		var status interp.ExitStatus
		if errors.As(runErr, &status) {
			res.ExitCode = int(status)
		} else {
			res.ExitCode = 1
		}
		if msg := strings.TrimSpace(res.Stderr); msg != "" && !strings.Contains(runErr.Error(), msg) {
			return res, fmt.Errorf("%w: %s", runErr, msg)
		}
		return res, runErr
	}
	return res, nil
}
