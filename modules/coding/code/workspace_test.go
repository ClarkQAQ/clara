package coding

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func runSearchTool(t *testing.T, tool model.AgentTool, input string) model.ToolResponse {
	t.Helper()
	result, err := tool.Run(t.Context(), model.ToolCall{Input: input})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestWorkspaceIgnoresRepositoryAndCollectsAllAncestorRules(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "outer", "project", "web")
	writeTestFile(t, home, "AGENTS.md", "global")
	writeTestFile(t, home, "outer/AGENTS.md", "outer")
	writeTestFile(t, home, "outer/project/.git", "invalid metadata")
	writeTestFile(t, home, "outer/project/AGENTS.md", "project")
	writeTestFile(t, cwd, "AGENTS.md", "ignored")
	writeTestFile(t, cwd, "AGENTS.override.md", "current")
	workspace, err := ResolveWorkspace(cwd)
	if err != nil || workspace.Cwd != workspace.Root || filepath.Base(workspace.Root) != "web" {
		t.Fatal(workspace, err)
	}
	for _, git := range []bool{true, false} {
		if !git {
			if err := os.Remove(filepath.Join(home, "outer", "project", ".git")); err != nil {
				t.Fatal(err)
			}
		}
		fragments, err := workspace.instructionFragments(t.Context(), home)
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, f := range fragments {
			if strings.HasPrefix(f.Source, home) || strings.HasPrefix(f.Source, filepath.Dir(filepath.Dir(filepath.Dir(workspace.Cwd)))) {
				found = append(found, f.Text)
			}
		}
		if !slices.Equal(found, []string{"global", "outer", "project", "current"}) {
			t.Fatal(found)
		}
	}
}

func TestSystemPromptFilesUseCurrentDirectoryOnly(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, "nested")
	writeTestFile(t, home, "SYSTEM.md", "global")
	writeTestFile(t, home, "APPEND_SYSTEM.md", "global appendix")
	writeTestFile(t, root, ".clara/SYSTEM.md", "ignored")
	writeTestFile(t, dir, ".clara/APPEND_SYSTEM.md", "project appendix")
	workspace, err := ResolveWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		got, err := workspace.systemPrompt(home, prompt.Config{})
		if err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	check("global\n\nproject appendix")
	writeTestFile(t, dir, ".clara/SYSTEM.md", "project")
	check("project\n\nproject appendix")
}
