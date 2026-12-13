// Package skills discovers Agent Skills (SKILL.md folders) from workspace or
// user-configured directories and adapts them into an ADK skilltoolset.
package skills

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/skilltoolset"
	"google.golang.org/adk/v2/tool/skilltoolset/skill"
)

// DefaultRelDirs are checked under WorkDir when no explicit Dirs are provided.
var DefaultRelDirs = []string{
	"skills",
	filepath.Join(".agents", "skills"),
	filepath.Join(".goost", "skills"), // where the workshop labs put skills
}

// Config configures where skills are discovered.
type Config struct {
	// WorkDir is the workspace root used to resolve relative paths and
	// DefaultRelDirs. Defaults to "." when empty.
	WorkDir string
	// Dirs overrides DefaultRelDirs when non-empty. Every configured directory
	// must exist and be a directory.
	Dirs []string
}

// Summary is the lightweight metadata of a discovered skill.
type Summary struct {
	Name        string
	Description string
}

// Catalog holds the resolved skill directories, backing ADK skill.Source, and
// the ADK SkillToolset. An empty Catalog (when no skill directories exist) is
// safe to use and returns a nil Toolset.
type Catalog struct {
	dirs    []string
	roots   []*os.Root
	source  skill.Source
	toolset *skilltoolset.SkillToolset
}

// ParseDirList splits a path-list-separated string (os.PathListSeparator) into
// trimmed, non-empty directory paths.
func ParseDirList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := filepath.SplitList(raw)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Load resolves skill directories, validates all discovered SKILL.md frontmatters,
// and builds an ADK SkillToolset when at least one skill directory is active.
func Load(ctx context.Context, cfg Config) (*Catalog, error) {
	dirs, err := resolveDirs(cfg)
	if err != nil {
		return nil, err
	}
	if len(dirs) == 0 {
		return &Catalog{}, nil
	}

	sources := make([]skill.Source, 0, len(dirs))
	roots := make([]*os.Root, 0, len(dirs))
	closeRoots := func() {
		for _, r := range roots {
			_ = r.Close()
		}
	}
	for _, dir := range dirs {
		// Skills are read outside the sandbox, so confine them to their
		// directory: os.Root refuses symlinks (and ..) that leave it, which
		// os.DirFS would follow to ~/.ssh or a blocked .env.
		root, err := os.OpenRoot(dir)
		if err != nil {
			closeRoots()
			return nil, fmt.Errorf("open skills dir %s: %w", dir, err)
		}
		roots = append(roots, root)
		sources = append(sources, skill.NewFileSystemSource(root.FS()))
	}

	var src skill.Source
	if len(sources) == 1 {
		src = sources[0]
	} else {
		src = skill.NewMergedSource(sources...)
	}

	// Validate all discovered SKILL.md files and check for duplicates upfront.
	if _, err := src.ListFrontmatters(ctx); err != nil {
		closeRoots()
		return nil, fmt.Errorf("load skills: %w", err)
	}

	ts, err := skilltoolset.New(ctx, skilltoolset.Config{Source: src})
	if err != nil {
		closeRoots()
		return nil, fmt.Errorf("create skill toolset: %w", err)
	}

	return &Catalog{
		dirs:    dirs,
		roots:   roots,
		source:  src,
		toolset: ts,
	}, nil
}

// Close releases all os.Root handles held by the catalog.
func (c *Catalog) Close() error {
	if c == nil || len(c.roots) == 0 {
		return nil
	}
	var errs []error
	for _, r := range c.roots {
		if r != nil {
			errs = append(errs, r.Close())
		}
	}
	c.roots = nil
	return errors.Join(errs...)
}

// Toolset returns the ADK tool.Toolset exposing list_skills, load_skill, and
// load_skill_resource, or nil when no skill directories are active.
func (c *Catalog) Toolset() tool.Toolset {
	if c == nil || c.toolset == nil {
		return nil
	}
	return c.toolset
}

// Dirs returns a copy of the active resolved skill directories.
func (c *Catalog) Dirs() []string {
	if c == nil || len(c.dirs) == 0 {
		return nil
	}
	out := make([]string, len(c.dirs))
	copy(out, c.dirs)
	return out
}

// List returns summaries for all currently available skills, sorted by Name.
func (c *Catalog) List(ctx context.Context) ([]Summary, error) {
	if c == nil || c.source == nil {
		return nil, nil
	}
	fms, err := c.source.ListFrontmatters(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(fms))
	for _, fm := range fms {
		out = append(out, Summary{
			Name:        fm.Name,
			Description: fm.Description,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func resolveDirs(cfg Config) ([]string, error) {
	workDir := cfg.WorkDir
	if workDir == "" {
		workDir = "."
	}
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("resolve workdir: %w", err)
	}

	explicit := len(cfg.Dirs) > 0
	candidates := cfg.Dirs
	if !explicit {
		candidates = DefaultRelDirs
	}

	seen := make(map[string]bool, len(candidates))
	var resolved []string
	for _, raw := range candidates {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		dir := raw
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(absWorkDir, dir)
		}
		dir = filepath.Clean(dir)

		info, err := os.Stat(dir)
		if err != nil {
			if os.IsNotExist(err) && !explicit {
				continue
			}
			return nil, fmt.Errorf("skills directory %q: %w", raw, err)
		}
		if !info.IsDir() {
			if !explicit {
				continue
			}
			return nil, fmt.Errorf("skills path %q is not a directory", raw)
		}

		canonical := dir
		if realDir, err := filepath.EvalSymlinks(dir); err == nil {
			canonical = realDir
		}
		if seen[canonical] {
			continue
		}
		seen[canonical] = true
		resolved = append(resolved, canonical)
	}
	return resolved, nil
}
