// Package sandbox provides cross-platform sandboxed file and hybrid shell tools
// for Google ADK Go agents. File tools are confined to the workspace directory;
// external shell commands follow Policy: read anywhere except home dot paths,
// write only the workspace and temp directories.
package sandbox

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// maxReadBytes caps how much of a file read_file returns to the model.
const maxReadBytes = 16 * 1024

// ReadFileArgs is the JSON schema input for read_file.
type ReadFileArgs struct {
	Path string `json:"path" jsonschema:"Relative path of the file to read inside the sandbox."`
}

// ReadFileResult is the JSON output for read_file.
type ReadFileResult struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// WriteFileArgs is the JSON schema input for write_file.
type WriteFileArgs struct {
	Path    string `json:"path" jsonschema:"Relative path of the file to create or overwrite inside the sandbox."`
	Content string `json:"content" jsonschema:"UTF-8 content to write to the file."`
}

// WriteFileResult is the JSON output for write_file.
type WriteFileResult struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}

// Sandbox is a single os.Root handle on a workspace directory. Every tool built from it
// (list_files, edit_file, read_file, write_file, run_shell) shares that handle, and Close
// releases it once.
type Sandbox struct {
	dir    string
	root   *os.Root
	policy Policy

	closeOnce sync.Once
	closeErr  error
}

// Open resolves workDir (defaults to ".") to its real, symlink-free absolute path and opens
// a single os.Root on it.
func Open(workDir string) (*Sandbox, error) {
	if workDir == "" {
		workDir = "."
	}
	absDir, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve absolute workDir: %w", err)
	}
	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return nil, fmt.Errorf("eval symlinks for workDir: %w", err)
	}
	policy, err := DefaultPolicy(realDir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(realDir)
	if err != nil {
		return nil, fmt.Errorf("open os.Root: %w", err)
	}
	return &Sandbox{dir: realDir, root: root, policy: policy}, nil
}

// Policy returns the filesystem boundary applied to sandboxed shell commands.
func (s *Sandbox) Policy() Policy { return s.policy }

// Dir returns the real absolute path of the sandbox directory.
func (s *Sandbox) Dir() string { return s.dir }

// Root returns the shared os.Root handle. Callers must not close it; use Sandbox.Close.
func (s *Sandbox) Root() *os.Root { return s.root }

// Close closes the underlying os.Root. It is safe to call more than once; later calls
// return the result of the first.
func (s *Sandbox) Close() error {
	s.closeOnce.Do(func() { s.closeErr = s.root.Close() })
	return s.closeErr
}

// rejectGitPath refuses paths that are .git or live under it, so the model cannot plant
// hooks or rewrite repository config.
func rejectGitPath(p string) error {
	cleaned := path.Clean(filepath.ToSlash(p))
	if cleaned == ".git" || strings.HasPrefix(cleaned, ".git/") {
		return fmt.Errorf("refusing to modify .git path: %s", p)
	}
	return nil
}

// FileTools returns the os.Root-confined read_file and write_file ADK tools.
func (s *Sandbox) FileTools() ([]tool.Tool, error) {
	root := s.root

	readTool, err := functiontool.New(functiontool.Config{
		Name:        "read_file",
		Description: "Read a UTF-8 file inside the sandboxed workspace directory.",
	}, func(_ adkagent.Context, args ReadFileArgs) (ReadFileResult, error) {
		if args.Path == "" {
			return ReadFileResult{}, fmt.Errorf("path is required")
		}
		if err := s.policy.rejectSecretPath(args.Path); err != nil {
			return ReadFileResult{}, err
		}
		data, err := root.ReadFile(args.Path)
		if err != nil {
			return ReadFileResult{}, err
		}
		content := string(data)
		if len(data) > maxReadBytes {
			content = string(data[:maxReadBytes]) + "\n... (truncated)"
		}
		return ReadFileResult{Path: args.Path, Content: content}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("create read_file tool: %w", err)
	}

	writeTool, err := functiontool.New(functiontool.Config{
		Name:        "write_file",
		Description: "Create or overwrite a UTF-8 file inside the sandboxed workspace directory, automatically creating parent subdirectories within the sandbox.",
	}, func(_ adkagent.Context, args WriteFileArgs) (WriteFileResult, error) {
		if args.Path == "" {
			return WriteFileResult{}, fmt.Errorf("path is required")
		}
		if err := rejectGitPath(args.Path); err != nil {
			return WriteFileResult{}, err
		}
		if err := s.policy.rejectProtectedWrite(args.Path); err != nil {
			return WriteFileResult{}, err
		}
		if err := s.policy.rejectSecretPath(args.Path); err != nil {
			return WriteFileResult{}, err
		}
		if dir := filepath.Dir(args.Path); dir != "." && dir != "" {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return WriteFileResult{}, err
			}
		}
		data := []byte(args.Content)
		if err := root.WriteFile(args.Path, data, 0o644); err != nil {
			return WriteFileResult{}, err
		}
		return WriteFileResult{
			Path:  args.Path,
			Bytes: len(data),
		}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("create write_file tool: %w", err)
	}

	return []tool.Tool{readTool, writeTool}, nil
}
