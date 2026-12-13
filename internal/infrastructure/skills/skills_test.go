package skills_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"

	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
	"github.com/neokn/goost/internal/infrastructure/skills"
)

func writeSkill(t *testing.T, baseDir, name, description, body string, resources map[string]string) {
	t.Helper()
	skillDir := filepath.Join(baseDir, name)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n---\n" + body
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	for rel, resContent := range resources {
		full := filepath.Join(skillDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(resContent), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestParseDirList(t *testing.T) {
	if got := skills.ParseDirList("   "); got != nil {
		t.Fatalf("ParseDirList(blank) = %v, want nil", got)
	}
	sep := string(os.PathListSeparator)
	got := skills.ParseDirList(" skills " + sep + sep + " /opt/skills ")
	if len(got) != 2 || got[0] != "skills" || got[1] != "/opt/skills" {
		t.Fatalf("ParseDirList = %#v", got)
	}
}

func TestLoadEmptyWorkspaceReturnsNilToolset(t *testing.T) {
	cat, err := skills.Load(context.Background(), skills.Config{WorkDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	t.Cleanup(func() { _ = cat.Close() })
	if cat.Toolset() != nil {
		t.Fatalf("expected nil Toolset when no skills dirs exist")
	}
	if dirs := cat.Dirs(); len(dirs) != 0 {
		t.Fatalf("Dirs = %v, want empty", dirs)
	}
	list, err := cat.List(context.Background())
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("List = %v, want empty", list)
	}
}

func TestLoadDiscoversDefaultDirsAndSortsSkills(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, filepath.Join(root, "skills"), "zeta-skill", "Last skill", "# Zeta\n", nil)
	writeSkill(t, filepath.Join(root, ".agents", "skills"), "alpha-skill", "First skill", "# Alpha\n", nil)
	writeSkill(t, filepath.Join(root, ".goost", "skills"), "mid-skill", "Lab skill", "# Mid\n", nil)

	cat, err := skills.Load(context.Background(), skills.Config{WorkDir: root})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	t.Cleanup(func() { _ = cat.Close() })
	if cat.Toolset() == nil {
		t.Fatal("expected non-nil Toolset")
	}
	if len(cat.Dirs()) != 3 {
		t.Fatalf("Dirs = %v, want 3", cat.Dirs())
	}

	got, err := cat.List(context.Background())
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("List len = %d, want 3: %+v", len(got), got)
	}
	if got[0].Name != "alpha-skill" || got[1].Name != "mid-skill" || got[2].Name != "zeta-skill" {
		t.Fatalf("List order = %+v, want sorted alpha-skill, mid-skill, zeta-skill", got)
	}
}

func TestLoadExplicitDirsDeduplicatesAndValidatesExistence(t *testing.T) {
	root := t.TempDir()
	custom := filepath.Join(root, "my-skills")
	writeSkill(t, custom, "custom-skill", "Custom skill", "# Custom\n", nil)
	// Also put a skill in default skills/ to verify explicit Dirs overrides defaults.
	writeSkill(t, filepath.Join(root, "skills"), "default-skill", "Default skill", "# Default\n", nil)

	cat, err := skills.Load(context.Background(), skills.Config{
		WorkDir: root,
		Dirs:    []string{"my-skills", custom},
	})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	t.Cleanup(func() { _ = cat.Close() })
	if len(cat.Dirs()) != 1 {
		t.Fatalf("Dirs = %v, want 1 deduplicated dir", cat.Dirs())
	}
	list, err := cat.List(context.Background())
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 1 || list[0].Name != "custom-skill" {
		t.Fatalf("List = %+v, want only custom-skill", list)
	}

	// Missing explicit directory must fail.
	if _, err := skills.Load(context.Background(), skills.Config{
		WorkDir: root,
		Dirs:    []string{"does-not-exist"},
	}); err == nil {
		t.Fatal("expected error for missing explicit skills directory")
	}

	// File path instead of directory must fail.
	filePath := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(filePath, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := skills.Load(context.Background(), skills.Config{
		WorkDir: root,
		Dirs:    []string{filePath},
	}); err == nil {
		t.Fatal("expected error when explicit skills path is a file")
	}
}

func TestLoadRejectsInvalidFrontmatterAndDuplicates(t *testing.T) {
	t.Run("mismatched skill name", func(t *testing.T) {
		root := t.TempDir()
		skillDir := filepath.Join(root, "skills", "dir-name")
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatal(err)
		}
		bad := "---\nname: other-name\ndescription: mismatch\n---\nbody\n"
		if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := skills.Load(context.Background(), skills.Config{WorkDir: root}); err == nil {
			t.Fatal("expected error for mismatched skill name")
		}
	})

	t.Run("duplicate skill name across dirs", func(t *testing.T) {
		root := t.TempDir()
		writeSkill(t, filepath.Join(root, "skills"), "dup-skill", "First", "# 1\n", nil)
		writeSkill(t, filepath.Join(root, ".agents", "skills"), "dup-skill", "Second", "# 2\n", nil)
		if _, err := skills.Load(context.Background(), skills.Config{WorkDir: root}); err == nil {
			t.Fatal("expected error for duplicate skill name across dirs")
		}
	})
}

// TestSkillToolsetIntegrationWithADK verifies the full ADK round-trip:
// SkillToolset injects <available_skills> into the LLM request, and the agent can
// call load_skill and load_skill_resource through adk.Assistant.
func TestSkillToolsetIntegrationWithADK(t *testing.T) {
	root := t.TempDir()
	writeSkill(
		t,
		filepath.Join(root, "skills"),
		"go-review",
		"Review Go code with a checklist.",
		"# Go Review\nAlways load references/checklist.md first.\n",
		map[string]string{
			"references/checklist.md": "- Check error wrapping\n- Check context cancellation\n",
		},
	)

	cat, err := skills.Load(context.Background(), skills.Config{WorkDir: root})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	t.Cleanup(func() { _ = cat.Close() })

	var sawAvailableSkills bool
	llm := &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(req *model.LLMRequest) (*model.LLMResponse, error) {
			if req.Config != nil && req.Config.SystemInstruction != nil {
				for _, p := range req.Config.SystemInstruction.Parts {
					if p != nil && strings.Contains(p.Text, "<available_skills>") && strings.Contains(p.Text, "go-review") {
						sawAvailableSkills = true
					}
				}
			}
			return adktest.ToolCallResponse("c1", "load_skill", map[string]any{"name": "go-review"}), nil
		},
		func(*model.LLMRequest) (*model.LLMResponse, error) {
			return adktest.ToolCallResponse("c2", "load_skill_resource", map[string]any{
				"skill_name":    "go-review",
				"resource_path": "references/checklist.md",
			}), nil
		},
		func(*model.LLMRequest) (*model.LLMResponse, error) {
			return adktest.TextResponse("Review complete."), nil
		},
	}}

	ag, err := adk.New(context.Background(), llm, adk.Options{
		Toolsets: []tool.Toolset{cat.Toolset()},
	})
	if err != nil {
		t.Fatalf("adk.New failed: %v", err)
	}

	var (
		gotSkillInstr string
		gotResource   string
		gotFinal      string
	)
	err = ag.Send(context.Background(), "Review my Go code", func(ev assistant.Event) error {
		for _, res := range ev.ToolResults {
			switch res.Name {
			case "load_skill":
				if s, ok := res.Response["instructions"].(string); ok {
					gotSkillInstr = s
				}
			case "load_skill_resource":
				if s, ok := res.Response["content"].(string); ok {
					gotResource = s
				}
			}
		}
		if !ev.Partial && ev.Text != "" {
			gotFinal = ev.Text
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if !sawAvailableSkills {
		t.Fatal("expected SkillToolset to inject <available_skills> with go-review into system instruction")
	}
	if !strings.Contains(gotSkillInstr, "Always load references/checklist.md first.") {
		t.Fatalf("load_skill instructions = %q", gotSkillInstr)
	}
	if !strings.Contains(gotResource, "Check error wrapping") {
		t.Fatalf("load_skill_resource content = %q", gotResource)
	}
	if gotFinal != "Review complete." {
		t.Fatalf("final reply = %q", gotFinal)
	}
}
