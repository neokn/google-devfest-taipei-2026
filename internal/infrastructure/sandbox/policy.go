package sandbox

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DefaultHomeDotAllow are the dot paths under the home directory that sandboxed
// commands may still read: git's own configuration and common user-level
// toolchain directories. Paths are relative to the home directory.
var DefaultHomeDotAllow = []string{
	".gitconfig",
	filepath.Join(".config", "git"),
	filepath.Join(".local", "bin"),
	".nvm",
	".asdf",
}

// DefaultProtectedFiles are workspace files that goost itself acts on outside
// the sandbox, so the agent may read them but never write, create, rename or
// delete them: .mcp.json lists the MCP server commands goost starts.
var DefaultProtectedFiles = []string{".mcp.json"}

// Policy is the filesystem boundary for sandboxed external commands:
//
//   - Read: everything, except first-level dot entries of Home (such as ~/.ssh,
//     ~/.aws, ~/.config), which are denied unless listed in HomeDotAllow.
//   - Write: Workspace and TempDirs only.
//   - Inside Workspace, secret files (.env and .env.*, any case, at any depth)
//     that git ignores, or ignored when the sandbox opened, can be neither read
//     nor written; see blockedSecrets.
//   - ProtectedFiles at the Workspace root are read-only, whether or not they
//     exist, matched case-insensitively.
//
// All paths are absolute and symlink-free, because the OS sandboxes match on
// real paths (macOS reports /var as /private/var).
type Policy struct {
	Home         string
	Workspace    string
	TempDirs     []string
	HomeDotAllow []string // relative to Home
	// InitialSecrets are the secrets blocked when the sandbox opened. They stay
	// blocked for the whole session, so rewriting .gitignore from inside the
	// sandbox cannot un-ignore them.
	InitialSecrets []string
	// ProtectedFiles are file names at the Workspace root that sandboxed
	// commands and in-process tools may read but not write.
	ProtectedFiles []string
}

// DefaultPolicy builds the policy for workspace from the current user's home
// directory and temp directories, and DefaultHomeDotAllow.
func DefaultPolicy(workspace string) (Policy, error) {
	ws, err := realPath(workspace)
	if err != nil {
		return Policy{}, fmt.Errorf("sandbox policy workspace: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Policy{}, fmt.Errorf("sandbox policy home: %w", err)
	}
	if home, err = realPath(home); err != nil {
		return Policy{}, fmt.Errorf("sandbox policy home: %w", err)
	}
	var temps []string
	seen := map[string]bool{}
	for _, t := range []string{os.TempDir(), "/tmp"} {
		rt, err := realPath(t)
		if err != nil || seen[rt] {
			continue // a missing temp dir is simply not granted
		}
		seen[rt] = true
		temps = append(temps, rt)
	}
	p := Policy{
		Home:           home,
		Workspace:      ws,
		TempDirs:       temps,
		HomeDotAllow:   append([]string(nil), DefaultHomeDotAllow...),
		ProtectedFiles: append([]string(nil), DefaultProtectedFiles...),
	}
	if err := p.snapshotSecrets(); err != nil {
		return Policy{}, err
	}
	return p, nil
}

// snapshotSecrets records the currently blocked secrets as InitialSecrets.
func (p *Policy) snapshotSecrets() error {
	secrets, err := p.blockedSecrets()
	if err != nil {
		return fmt.Errorf("sandbox policy secrets: %w", err)
	}
	p.InitialSecrets = secrets
	return nil
}

// wasInitialSecret reports whether the workspace-relative rel names one of
// InitialSecrets, case-insensitively (see IsSecretName).
func (p Policy) wasInitialSecret(rel string) bool {
	target := strings.ToLower(filepath.Join(p.Workspace, rel))
	for _, s := range p.InitialSecrets {
		if strings.ToLower(s) == target {
			return true
		}
	}
	return false
}

// realPath returns the absolute, symlink-free form of p.
func realPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// IsSecretName reports whether a file name is a workspace secret: .env or
// .env.<anything>, compared case-insensitively because macOS and Windows
// file systems open .ENV and .env as the same file.
func IsSecretName(name string) bool {
	lower := strings.ToLower(name)
	return lower == ".env" || strings.HasPrefix(lower, ".env.")
}

// rejectSecretPath refuses a workspace-relative path that is a blocked secret,
// so in-process tools enforce the same rule as the OS sandbox. The path is
// checked both as named and after resolving symlinks, so a link such as
// x -> .env cannot be used to read the secret under another name.
func (p Policy) rejectSecretPath(rel string) error {
	for _, c := range p.pathCandidates(rel) {
		if !IsSecretName(filepath.Base(c)) {
			continue
		}
		if p.wasInitialSecret(c) {
			return fmt.Errorf("refusing to access secret file: %s", rel)
		}
		ignored, isRepo := gitIgnored(p.Workspace, []string{c})
		if !isRepo || ignored[c] {
			return fmt.Errorf("refusing to access secret file: %s", rel)
		}
	}
	return nil
}

// rejectProtectedWrite refuses writing a workspace-relative path that is one of
// ProtectedFiles, named directly or through symlinks (including a link to a
// protected file that does not exist yet).
func (p Policy) rejectProtectedWrite(rel string) error {
	for _, c := range p.pathCandidates(rel) {
		for _, f := range p.ProtectedFiles {
			if strings.EqualFold(c, f) {
				return fmt.Errorf("refusing to write protected file: %s", rel)
			}
		}
	}
	return nil
}

// pathCandidates returns rel cleaned, plus the workspace-relative path it
// reaches after following symlinks, when that stays inside the workspace.
// Unlike filepath.EvalSymlinks it also resolves a link whose target does not
// exist yet, because writing through it would create that target.
func (p Policy) pathCandidates(rel string) []string {
	out := []string{filepath.Clean(rel)}
	path := filepath.Join(p.Workspace, rel)
	for range 40 {
		fi, err := os.Lstat(path)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			break
		}
		target, err := os.Readlink(path)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = target
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return out
	}
	if r, err := filepath.Rel(p.Workspace, filepath.Join(dir, filepath.Base(path))); err == nil && filepath.IsLocal(r) && r != out[0] {
		out = append(out, r)
	}
	return out
}

// homeDotEntries lists the first-level dot entries of Home that are denied,
// i.e. not themselves in HomeDotAllow. Nested allow entries (such as
// .config/git) are re-allowed separately by each OS backend.
func (p Policy) homeDotEntries() ([]os.DirEntry, error) {
	entries, err := os.ReadDir(p.Home)
	if err != nil {
		return nil, err
	}
	allowTop := map[string]bool{}
	for _, a := range p.HomeDotAllow {
		if !strings.ContainsRune(filepath.ToSlash(a), '/') {
			allowTop[a] = true
		}
	}
	var out []os.DirEntry
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") && !allowTop[e.Name()] {
			out = append(out, e)
		}
	}
	return out, nil
}

// blockedSecrets returns the absolute paths of workspace secret files the
// sandbox must deny: .env and .env.* files (skipping .git) that git ignores
// now, plus the InitialSecrets that still exist.
// Tracked or unignored ones, such as a committed .env.example, stay readable.
// Outside a git repository nothing tells templates from secrets, so every
// .env* file is blocked.
func (p Policy) blockedSecrets() ([]string, error) {
	var rels []string
	err := filepath.WalkDir(p.Workspace, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if path == p.Workspace {
				return err
			}
			return nil // unreadable subtrees are skipped, not fatal
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() && IsSecretName(d.Name()) {
			rel, err := filepath.Rel(p.Workspace, path)
			if err != nil {
				return err
			}
			rels = append(rels, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	add := func(abs string) {
		if key := strings.ToLower(abs); !seen[key] {
			seen[key] = true
			out = append(out, abs)
		}
	}
	if len(rels) > 0 {
		ignored, isRepo := gitIgnored(p.Workspace, rels)
		for _, rel := range rels {
			if !isRepo || ignored[rel] {
				add(filepath.Join(p.Workspace, rel))
			}
		}
	}
	for _, s := range p.InitialSecrets {
		if _, err := os.Lstat(s); err == nil {
			add(s)
		}
	}
	return out, nil
}

// gitIgnored asks the host git which workspace-relative paths are ignored.
// isRepo is false when git is unavailable or ws is not inside a repository
// (check-ignore exits 128), and callers then treat every path as ignored.
func gitIgnored(ws string, rels []string) (ignored map[string]bool, isRepo bool) {
	var in bytes.Buffer
	for _, r := range rels {
		in.WriteString(filepath.ToSlash(r))
		in.WriteByte(0)
	}
	// This git runs outside the sandbox, on a .git/config that sandboxed
	// commands can write: disable fsmonitor, the config key that makes
	// check-ignore run an arbitrary program.
	cmd := exec.Command("git", "-c", "core.fsmonitor=false", "-C", ws, "check-ignore", "--stdin", "-z")
	cmd.Stdin = &in
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			return nil, false // 128: not a repository or git failed
		}
		// 1: none of the paths is ignored
	}
	ignored = map[string]bool{}
	for _, f := range bytes.Split(out, []byte{0}) {
		if len(f) > 0 {
			ignored[filepath.FromSlash(string(f))] = true
		}
	}
	return ignored, true
}
