package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/subagent"
	"clara/pkg/tool/verification"
)

func TestPersistentParallelRevision(t *testing.T) {
	var workers, reviews atomic.Int32
	bothStarted := make(chan struct{})
	m := fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		body := contextText(call.Prompt)
		checkEffort := func(want model.ReasoningEffort) {
			t.Helper()
			if level := call.ProviderOptions.ReasoningEffort; level == nil || *level != want {
				t.Errorf("expected effort %q, got %v", want, level)
			}
		}
		if strings.Contains(body, "<task_assignment>") {
			if strings.Contains(body, "Active workflows: swarm") {
				t.Error("child inherited proactive delegation")
			}
			if strings.Contains(body, "Current role: verifier") {
				checkEffort("low")
				var direct []string
				for _, item := range call.Tools {
					direct = append(direct, item.GetName())
				}
				if strings.Join(direct, ",") != "codemode,read,shell,view" {
					t.Errorf("unexpected verifier tools: %v", direct)
				}
				hasReport := false
				for _, item := range call.ScriptTools {
					switch item.GetName() {
					case "clara__verification__report":
						hasReport = true
					case "handoff", "edit", "write":
						t.Errorf("verifier exposed %s", item.GetName())
					}
				}
				brief := session.Text(call.Prompt[len(call.Prompt)-1])
				if !hasReport || !strings.Contains(body, "<codemode>") || !strings.Contains(brief, "tools.clara__verification__report") {
					t.Error("verifier is missing the script tool or its instructions")
				}
				if !strings.Contains(brief, "Build API done") || !strings.Contains(brief, "Build UI done") {
					t.Error("verifier did not receive both worker reports")
				}
				if reviews.Add(1) == 1 {
					return toolReply("clara__verification__report", verification.Verdict{Status: "needs_work", Evidence: "Missing API test"}, 1), nil
				}
				if !strings.Contains(brief, "Regression covered") {
					t.Error("verifier did not receive the follow-up report")
				}
				return toolReply("clara__verification__report", verification.Verdict{Status: "passed", Evidence: "API test passed"}, 2), nil
			}
			task := session.Text(call.Prompt[len(call.Prompt)-1])
			if task == "Build UI" {
				checkEffort("high")
			} else {
				checkEffort("medium")
			}
			if task == "Add API test" {
				return demoText("Regression covered"), nil
			}
			if workers.Add(1) == 2 {
				close(bothStarted)
			}
			select {
			case <-bothStarted:
				return demoText(task + " done"), nil
			case <-time.After(4 * time.Second):
				return nil, fmt.Errorf("workers did not run concurrently")
			}
		}
		checkEffort("xhigh")
		if !strings.Contains(body, "Active workflows: swarm, persistent") || !strings.Contains(body, `Subagent reasoning levels on the current model: ["low","medium","high","xhigh"]`) {
			return nil, fmt.Errorf("missing parallel or persistent workflow")
		}
		switch len(taskToolOutputs(call.Prompt)) {
		case 0:
			return toolReply("codemode", map[string]string{"code": `return await Promise.all(["API","UI"].map(job => tools.clara__subagent__spawn({name:job.toLowerCase(),task:"Build "+job,reasoning:job==="API"?"medium":"high"})))`}, 1), nil
		case 1:
			if strings.Contains(body, "Missing API test") {
				if !strings.Contains(body, "Build API done") || !strings.Contains(body, "Build UI done") {
					t.Error("first review did not follow both worker reports")
				}
				return toolReply("clara__subagent__send", map[string]string{"to": "api", "message": "Add API test"}, 2), nil
			}
			return demoText("First candidate"), nil
		case 2:
			if strings.Contains(body, "Regression covered") {
				return demoText("Verified revision"), nil
			}
			return demoText("Pending revision"), nil
		default:
			return nil, fmt.Errorf("unexpected tool calls")
		}
	}}
	c, _ := testHost(t, t.TempDir(), m)
	c.Host.Config.Models["fixture"] = setting.Model{ID: "fixture", SupportedReasoningLevels: []model.ReasoningEffort{"low", "medium", "high", "xhigh"}}
	if err := c.ChangeReasoningSelection(t.Context(), "", "fixture", "low", "low", core.Persistent); err != nil {
		t.Fatal(err)
	}
	got := finish(t, c, prompt.Execute, "Build the API and UI").Response.Content.Text()
	if got != "Verified revision" || workers.Load() != 2 || reviews.Load() != 2 {
		t.Fatalf("answer=%q workers=%d reviews=%d", got, workers.Load(), reviews.Load())
	}
}

func TestPersistentTurnAndReplay(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := c.Store.SetRuntimeMode(core.Persistent); err != nil {
		t.Fatal(err)
	}
	run, err := c.Start(ctx, prompt.Execute, "check")
	if err != nil {
		t.Fatal(err)
	}
	result, err := run.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.Response.Content.Text() != "Demo response: check" {
		t.Fatalf("final %v", result.Response.Content.Text())
	}
	turns, err := c.Store.Turns()
	if err != nil || len(turns) != 1 || turns[0].RuntimeMode != core.Persistent {
		t.Fatalf("turns %+v: %v", turns, err)
	}
	team, states := 0, 0
	var child subagent.Event
	for _, e := range turns[0].Cells {
		switch e.Kind {
		case "team":
			if err := json.Unmarshal([]byte(e.Text), &child); err != nil || child.Text != "" || child.ID == "" {
				t.Fatalf("summary: %+v %v", child, err)
			}
			team++
		case "runtime":
			states++
		}
	}
	if team < 2 || states < 2 {
		t.Fatalf("missing activities: %+v", turns[0].Cells)
	}
	page, err := c.Store.TaskHistory(ctx, appwire.Request{SessionID: c.Store.Meta().ID, TaskID: child.ID})
	if err != nil || len(page.Events) < 2 || !strings.Contains(page.Events[0].Text, `"kind":"started"`) ||
		!strings.Contains(page.Events[len(page.Events)-1].Text, `"kind":"completed"`) {
		t.Fatalf("task transcript: %+v %v", page, err)
	}
	if c.Store.Meta().TotalUsage.TotalTokens != 30 {
		t.Fatalf("usage: %+v", c.Store.Meta().TotalUsage)
	}
}
