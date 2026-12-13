package sandbox

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strings"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// ListFilesArgs is the JSON schema input for list_files.
type ListFilesArgs struct {
	Dir string `json:"dir,omitempty" jsonschema:"Relative directory to list (default '.')."`
}

// ListFilesResult is the JSON output for list_files.
type ListFilesResult struct {
	Files []string `json:"files"`
}

// EditFileArgs is the JSON schema input for edit_file.
type EditFileArgs struct {
	Path    string `json:"path" jsonschema:"Relative path of the existing file to modify."`
	OldText string `json:"old_text" jsonschema:"Exact existing text to replace (must match once)."`
	NewText string `json:"new_text" jsonschema:"Replacement text."`
}

// EditFileResult is the JSON output for edit_file.
type EditFileResult struct {
	Path string `json:"path"`
}

// WorkspaceTools creates the list_files and edit_file ADK function tools bound to the
// sandbox's os.Root. read_file and write_file come from FileTools and run_shell from
// ShellTool.
func (s *Sandbox) WorkspaceTools() ([]tool.Tool, error) {
	listTool, err := functiontool.New(functiontool.Config{
		Name:        "list_files",
		Description: "List files in the workspace directory (skipping .git and bin).",
	}, func(_ adkagent.Context, args ListFilesArgs) (ListFilesResult, error) {
		return s.ListFiles(args)
	})
	if err != nil {
		return nil, err
	}

	editTool, err := functiontool.New(functiontool.Config{
		Name:        "edit_file",
		Description: "Modify an existing UTF-8 file inside the workspace by replacing an exact unique old_text match with new_text.",
	}, func(_ adkagent.Context, args EditFileArgs) (EditFileResult, error) {
		return s.EditFile(args)
	})
	if err != nil {
		return nil, err
	}

	return []tool.Tool{listTool, editTool}, nil
}

// ListFiles walks a workspace directory confined by os.Root and returns relative file paths.
func (s *Sandbox) ListFiles(args ListFilesArgs) (ListFilesResult, error) {
	dir := args.Dir
	if dir == "" {
		dir = "."
	} else {
		dir = path.Clean(filepath.ToSlash(dir))
	}
	var files []string
	err := fs.WalkDir(s.root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "bin" {
				return fs.SkipDir
			}
			return nil
		}
		files = append(files, p)
		return nil
	})
	if err != nil {
		return ListFilesResult{}, err
	}
	sort.Strings(files)
	return ListFilesResult{Files: files}, nil
}

// EditFile replaces a single unique occurrence of OldText with NewText inside the workspace via os.Root.
func (s *Sandbox) EditFile(args EditFileArgs) (EditFileResult, error) {
	if args.Path == "" {
		return EditFileResult{}, fmt.Errorf("path is required")
	}
	if args.OldText == "" {
		return EditFileResult{}, fmt.Errorf("old_text must not be empty")
	}
	if err := rejectGitPath(args.Path); err != nil {
		return EditFileResult{}, err
	}
	if err := s.policy.rejectProtectedWrite(args.Path); err != nil {
		return EditFileResult{}, err
	}
	if err := s.policy.rejectSecretPath(args.Path); err != nil {
		return EditFileResult{}, err
	}
	info, err := s.root.Stat(args.Path)
	if err != nil {
		return EditFileResult{}, err
	}
	data, err := s.root.ReadFile(args.Path)
	if err != nil {
		return EditFileResult{}, err
	}
	content := string(data)
	count := strings.Count(content, args.OldText)
	if count == 0 {
		return EditFileResult{}, fmt.Errorf("old_text not found in %s", args.Path)
	}
	if count > 1 {
		return EditFileResult{}, fmt.Errorf("old_text matches %d times in %s; provide more surrounding context so it matches once", count, args.Path)
	}
	updated := strings.Replace(content, args.OldText, args.NewText, 1)
	if err := s.root.WriteFile(args.Path, []byte(updated), info.Mode().Perm()); err != nil {
		return EditFileResult{}, err
	}
	return EditFileResult{Path: args.Path}, nil
}
