package coding

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestCodeIgnoresLegacyToolGroups(t *testing.T) {
	var request model.Call
	c, host := testHost(t, t.TempDir(), fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		request = call
		return demoText("Done"), nil
	}})
	if err := os.WriteFile(filepath.Join(host.Config.Home, "config.toml"), []byte(`disabled_tool_groups = "terminal"`), 0600); err != nil {
		t.Fatal(err)
	}
	meta := session.Meta{Project: c.Workspace.Root, Cwd: c.Workspace.Cwd, Model: "fixture"}
	if err := json.Unmarshal([]byte(`{"ToolGroups":{"codemode":false,"coding":false}}`), &meta); err != nil {
		t.Fatal(err)
	}
	chat, err := host.Open(t.Context(), c.Workspace, session.New(host.Config.Home, meta), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	finish(t, chat, prompt.Execute, "inspect")
	for _, name := range []string{"codemode", "shell", "read", "write", "edit"} {
		if !slices.ContainsFunc(request.Tools, func(tool model.Tool) bool { return tool.GetName() == name }) {
			t.Errorf("missing direct tool %s", name)
		}
	}
	if !slices.ContainsFunc(request.ScriptTools, func(tool model.Tool) bool { return tool.GetName() == "clara__terminal__open" }) ||
		!strings.Contains(contextText(request.Prompt), "clara__terminal") {
		t.Fatal("terminal missing from the script catalog or prompt")
	}
}
