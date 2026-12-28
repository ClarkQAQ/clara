package coding

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"clara/internal/setting"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func checkViewCatalog(t *testing.T, call model.Call, enabled bool) {
	t.Helper()
	for _, tools := range [][]model.Tool{call.Tools, call.ScriptTools} {
		count := 0
		for _, item := range tools {
			if item.GetName() == "view" {
				count++
			}
		}
		if count > 1 || (count == 1) != enabled {
			t.Errorf("view catalog count %d, enabled %v", count, enabled)
		}
	}
}

func checkViewImages(t *testing.T, call model.Call, want int) {
	t.Helper()
	var seen int
	for _, m := range call.Prompt {
		for _, part := range m.Content {
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				picture, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Output)
				if !ok || picture.MediaType != "image/png" || !strings.HasPrefix(picture.Data, "iVBOR") || strings.Count(picture.Text, "8x6") != 1 || strings.Contains(picture.Text, "iVBOR") {
					t.Errorf("incorrect picture response for %s", result.ToolCallID)
				}
				seen++
			}
		}
	}
	if seen != want {
		t.Errorf("%d image results, want %d", seen, want)
	}
}

func TestReadRedirectsImagesToView(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "shot.png", string(imageFixture(t)))
	var steps atomic.Int32
	c, _ := testHost(t, root, fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		switch n := int(steps.Add(1)); n {
		case 1:
			return toolReply("read", map[string]string{"path": "shot.png"}, n), nil
		case 2:
			return toolReply("codemode", map[string]string{"code": `return await tools.read({path:"shot.png"})`}, n), nil
		default:
			outputs := taskToolOutputs(call.Prompt)
			if len(outputs) != 2 {
				t.Errorf("expected two read errors, got %d", len(outputs))
			}
			for _, output := range outputs {
				if !strings.Contains(output, "Use view") || strings.Contains(output, "iVBOR") {
					t.Errorf("unexpected image read response: %q", output)
				}
			}
			return demoText("done"), nil
		}
	}})
	finish(t, c, prompt.Execute, "Read a screenshot.")
}

func TestViewDirectAndScript(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   prompt.Mode
		review bool
	}{
		{"execute", prompt.Execute, false}, {"plan", prompt.Plan, false}, {"review", prompt.Execute, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			initTestGit(t, root)
			writeTestFile(t, root, "shot.png", string(imageFixture(t)))
			var steps atomic.Int32
			c, _ := testHost(t, root, fixtureModel{reply: func(call model.Call) (*model.Response, error) {
				checkViewCatalog(t, call, true)
				n := int(steps.Add(1))
				if n == 1 {
					return toolReply("view", map[string]string{"path": "shot.png"}, n), nil
				}
				if n == 3 && !strings.Contains(contextText(call.Prompt), "tools.view(") {
					t.Error("view script guidance missing")
				}
				checkViewImages(t, call, n-1)
				if n == 2 {
					return toolReply("codemode", map[string]string{"code": `const pic = await tools.view({path:"shot.png"}); text(pic.note); image(pic)`}, n), nil
				}
				return demoText("ok"), nil
			}})
			run, err := c.Start(t.Context(), tc.mode, "Inspect the screenshot.", tc.review)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = run.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}
			turn, err := c.Store.ReadTurn(0)
			if err != nil {
				t.Fatal(err)
			}
			var calls int
			for _, cell := range turn.Cells {
				if cell.Tool == nil {
					continue
				}
				tool := activityView(*cell.Tool)
				if tool.Name == "view" {
					if tool.Title != "View" || tool.Detail != "shot.png" {
						t.Fatalf("view activity: %+v", tool)
					}
					calls++
				}
				if !strings.Contains(tool.Output, "8x6") || strings.Contains(tool.Output, "iVBOR") {
					t.Errorf("%s preview %q", tool.Name, tool.Output)
				}
			}
			if steps.Load() != 3 || calls != 2 {
				t.Fatalf("requests %d, view calls %d", steps.Load(), calls)
			}
		})
	}
}

func TestViewModelAndChildGrants(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "child/shot.png", string(imageFixture(t)))
	var steps atomic.Int32
	c, _ := testHost(t, root, fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		n := int(steps.Add(1))
		checkViewCatalog(t, call, n != 1)
		switch n {
		case 1:
			if strings.Contains(contextText(call.Prompt), "tools.view(") {
				t.Error("text model received view guidance")
			}
			return demoText("text only"), nil
		case 2:
			return toolReply("codemode", map[string]string{"code": `return await tools.clara__subagent__spawn({name:"check",role:"explorer",task:"Inspect the image.",location:{folder:"child"},tools:["view"],once:true})`}, n), nil
		case 3:
			policy := contextText(call.Prompt)
			if !strings.Contains(policy, filepath.Join(root, "child")) || !strings.Contains(policy, "Native host paths") || strings.Contains(policy, "tools.read(") {
				t.Error("view-only child lost paths or received read")
			}
			return toolReply("view", map[string]string{"path": "shot.png"}, n), nil
		case 4:
			checkViewImages(t, call, 1)
			return demoText("inspected"), nil
		case 5:
			if !strings.Contains(strings.Join(taskToolOutputs(call.Prompt), ""), "inspected") {
				t.Error("missing child response")
			}
			return demoText("ok"), nil
		default:
			return nil, fmt.Errorf("unexpected request %d", n)
		}
	}})
	c.Host.Config.Models["second"] = setting.Model{ID: "second", InputModalities: []string{"text"}}
	for _, name := range []string{"second", "fixture"} {
		if err := c.ChangeModel(t.Context(), name, ""); err != nil {
			t.Fatal(err)
		}
		task, err := c.buildTask(t.Context(), tool.TaskSpec{Name: "check", Role: "verifier"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		view := false
		for _, item := range task.Tools {
			if item.Info().Name == "view" {
				view = true
			}
		}
		if view != (name == "fixture") {
			t.Errorf("incorrect view grant for %s verifier", name)
		}
		finish(t, c, prompt.Execute, "check")
	}
	if steps.Load() != 5 {
		t.Fatalf("model requests %d", steps.Load())
	}
}
