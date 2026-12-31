package coding

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/models"
)

func TestModelListUsesCurrentProvider(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	c.Host.Config.Models["hidden"] = setting.Model{Visibility: "hidden"}
	c.Host.Config.Models["fixture"] = setting.Model{SupportedReasoningLevels: []model.ReasoningEffort{"high"}, ReasoningLabels: map[string]string{"high": "Deep"}}
	read := func(cursor string) models.Page {
		t.Helper()
		result, err := c.modelList().Run(t.Context(), model.ToolCall{Input: jsonText(map[string]any{"cursor": cursor, "limit": 1})})
		var page models.Page
		if err != nil || result.IsError || json.Unmarshal([]byte(result.Content), &page) != nil || len(page.Models) != 1 {
			t.Fatalf("unexpected model page %s %v", result.Content, err)
		}
		return page
	}
	page := read("")
	if page.DefaultAlias != "fixture" || page.Models[0].Alias != "fixture" || len(page.Models[0].ReasoningLevels) != 1 || page.Models[0].ReasoningLevels[0].DisplayName != "Deep" || page.NextCursor == "" {
		t.Fatal(page)
	}
	if page = read(page.NextCursor); page.Models[0].Alias != "second" || page.NextCursor != "" {
		t.Fatal(page)
	}
}

func TestScriptContextChangeDuringTurn(t *testing.T) {
	for _, action := range []string{"fold", "compress"} {
		t.Run(action, func(t *testing.T) {
			step := 0
			m := compactionRunModel{}
			m.summarize = func(_ context.Context, call model.Call) (*model.Response, error) {
				checkModelPrompts(t, jsonText(call.Prompt), 1, 0)
				if action != "compress" || !strings.Contains(jsonText(call.Prompt), "old request") || strings.Contains(jsonText(call.Prompt), "active request") {
					return nil, errors.New("wrong summary boundary")
				}
				return demoText("test summary"), nil
			}
			m.reply = func(call model.Call) (*model.Response, error) {
				checkModelPrompts(t, jsonText(call.Prompt), 1, 1)
				step++
				switch step {
				case 1:
					return demoText("old answer"), nil
				case 2:
					return toolReply("clara__context__"+action, map[string]any{}, 2), nil
				}
				body, _ := json.Marshal(call.Prompt)
				expected := "Earlier exchanges were folded."
				if action == "compress" {
					expected = "test summary"
				}
				for _, marker := range []string{expected, "active request", "The context will update on the next step"} {
					if !strings.Contains(string(body), marker) {
						t.Errorf("missing %s", marker)
					}
				}
				return demoText("done"), nil
			}
			c, _ := testHost(t, t.TempDir(), m)
			configureModelPrompts(c)
			if err := c.ChangeModel(t.Context(), "fixture", ""); err != nil {
				t.Fatal(err)
			}
			finish(t, c, prompt.Execute, "old request")
			finish(t, c, prompt.Execute, "active request")
			history, state := c.Session.PromptSnapshot()
			window, err := prompt.LoadWindow(state)
			if err != nil || !window.Matches(history) || len(history) < 5 || step != 3 || !slices.ContainsFunc(history, func(m model.Message) bool { return m.Metadata != nil && m.Metadata.Kind == "handoff" }) || session.Text(history[len(history)-1]) != "done" {
				t.Fatalf("invalid checkpoint steps=%d messages=%d err=%v", step, len(history), err)
			}
		})
	}
}
