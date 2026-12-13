package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// bwrapMountArgs renders p as bubblewrap mount arguments. bwrap has no path
// patterns, so denied entries are listed from disk at call time:
//
//  1. the whole host read-only, with fresh /dev, /proc and an empty /tmp;
//  2. each denied first-level dot entry of Home hidden (an empty tmpfs over a
//     directory, /dev/null over a file);
//  3. nested HomeDotAllow paths (such as .config/git) bound back read-only;
//  4. temp dirs outside /tmp and the workspace bound read-write, workspace last
//     because it may itself live under a hidden dot directory;
//  5. existing ProtectedFiles bound read-only;
//  6. blocked workspace secret files hidden behind /dev/null.
//
// Source paths always refer to the host, so re-binding a path under a hidden
// directory exposes the real one.
func bwrapMountArgs(p Policy) ([]string, error) {
	args := []string{
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
	}

	dots, err := p.homeDotEntries()
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("list home dot entries: %w", err)
	}
	for _, e := range dots {
		full := filepath.Join(p.Home, e.Name())
		info, err := os.Stat(full) // follow symlinks: hide what the link points at
		if err != nil {
			continue // dangling link: nothing readable behind it
		}
		if info.IsDir() {
			args = append(args, "--tmpfs", full)
		} else {
			args = append(args, "--ro-bind", os.DevNull, full)
		}
	}

	for _, a := range p.HomeDotAllow {
		if !strings.ContainsRune(filepath.ToSlash(a), '/') {
			continue // first-level allow entries were never hidden
		}
		full := filepath.Join(p.Home, a)
		if _, err := os.Stat(full); err == nil {
			args = append(args, "--ro-bind", full, full)
		}
	}

	for _, t := range p.TempDirs {
		if t == "/tmp" || strings.HasPrefix(t, "/tmp/") {
			continue // already an empty, writable tmpfs
		}
		args = append(args, "--bind", t, t)
	}
	args = append(args, "--bind", p.Workspace, p.Workspace)
	// Protected files are bound read-only over themselves. bwrap can only
	// mount over an existing file, so a protected file that does not exist yet
	// stays creatable on Linux.
	for _, f := range p.ProtectedFiles {
		full := filepath.Join(p.Workspace, f)
		if info, err := os.Lstat(full); err == nil && info.Mode().IsRegular() {
			args = append(args, "--ro-bind", full, full)
		}
	}

	secrets, err := p.blockedSecrets()
	if err != nil {
		return nil, fmt.Errorf("list workspace secrets: %w", err)
	}
	for _, s := range secrets {
		args = append(args, "--ro-bind", os.DevNull, s)
	}
	return args, nil
}
