package coding

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestToolDetailsSurvivePagingAndHistory(t *testing.T) {
	longPath := strings.Repeat("路径", 3000)
	script := `await Promise.allSettled([tools.read({path:"` + longPath + `"}), tools.read({path:"fail"})]); return "finished"`
	text := strings.Repeat("回显", 4000) + "end\n"
	failure := strings.Repeat("错误", 4000) + "end"
	var hits atomic.Int32
	requests := 0
	c, host := testHost(t, t.TempDir(), fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		requests++
		switch requests {
		case 1:
			return toolReply("read", map[string]string{"path": "direct"}, 1), nil
		case 2:
			return toolReply("codemode", map[string]string{"code": script}, 2), nil
		default:
			outputs := strings.Join(taskToolOutputs(call.Prompt), "")
			if strings.Contains(outputs, text) || strings.Contains(outputs, failure) || !strings.Contains(outputs, "finished") {
				t.Error("display details changed the model result")
			}
			return demoText("Done."), nil
		}
	}})
	c.Host.Config.Tools.OutputBytes = 1024
	type input struct {
		Path string `json:"path"`
	}
	for i, item := range c.items {
		if item.Info().Name == "read" {
			c.items[i] = tool.Func(tool.Definition{Name: "read", Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true}, func(ctx context.Context, v input) (tool.Result, error) {
				hits.Add(1)
				if v.Path == "fail" {
					return tool.ErrorResult(failure), nil
				}
				return tool.TextResult(text), nil
			})
		}
	}
	finish(t, c, prompt.Execute, "Inspect")
	turn, err := c.Store.ReadTurn(0)
	if err != nil {
		t.Fatal(err)
	}
	history, err := session.HistoryTurn(t.Context(), host.Config.Home, c.Session.ID(), turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	var direct, nested, failed, parent bool
	for _, cell := range history.Cells {
		if cell.Tool == nil {
			continue
		}
		a := *cell.Tool
		preview := session.DisplayToolActivity(host.Config.Home, a, false)
		full := session.DisplayToolActivity(host.Config.Home, a, true)
		if full.OutputIncomplete || full.OutputSaveError != "" || full.Omitted != 0 {
			t.Fatalf("missing details for %s: %s", a.Name, full.OutputSaveError)
		}
		if a.Name == "codemode" {
			parent = preview.Code() == script && full.Output == "finished" && a.Code() != script
			continue
		}
		wire := activityView(a)
		if wire.OutputKnown || wire.OutputBytes != 0 || wire.OutputIncomplete || wire.Output == text || wire.Error == failure {
			t.Error("TUI details leaked into ACP")
		}
		if a.Status == "failed" {
			failed = full.Error == failure && a.ParentToolCallID != "" && a.ErrorRef != ""
			continue
		}
		if full.Output != text || full.OutputBytes != int64(len(text)) || a.OutputRef == "" || !strings.Contains(a.Output, "read") {
			t.Fatalf("lost paged %s output, expanded bytes %d, preview bytes %d", a.CallID, len(full.Output), len(a.Output))
		}
		if a.ParentToolCallID == "" {
			direct = true
		} else {
			nested = strings.Contains(full.Arguments, longPath) && !strings.Contains(a.Arguments, longPath)
		}
	}
	if !direct || !nested || !failed || !parent || hits.Load() != 3 || requests != 3 {
		t.Fatalf("direct=%t nested=%t failed=%t parent=%t hits=%d requests=%d", direct, nested, failed, parent, hits.Load(), requests)
	}
}
