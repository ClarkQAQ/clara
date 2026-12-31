package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool/subagent"
)

type replayMetrics struct {
	Scenario      string `json:"scenario"`
	Strategy      string `json:"strategy"`
	Model         string `json:"model"`
	WorkerModel   string `json:"worker_model"`
	Calls         int32  `json:"calls"`
	FirstResultUS int64  `json:"first_result_us"`
	DurationUS    int64  `json:"duration_us"`
	Rework        int32  `json:"rework"`
	SideEffects   int    `json:"side_effects"`
	InputTokens   *int64 `json:"input_tokens"`
	OutputTokens  *int64 `json:"output_tokens"`
	CacheRead     *int64 `json:"cache_read_tokens"`
	CacheWrite    *int64 `json:"cache_write_tokens"`
	Passed        bool   `json:"passed"`
}

// Run the same actual workspace operations through the direct and delegated
// tool paths. The local model fixtures report neither tokens nor cache hits.
func TestDelegationReplay(t *testing.T) {
	for _, scenario := range []string{"lookup", "cross_module", "artifact", "shared_dir"} {
		for _, strategy := range []string{"direct", "same_model", "different_model"} {
			t.Run(scenario+"/"+strategy, func(t *testing.T) { replayAssignment(t, scenario, strategy) })
		}
	}
}

func replayAssignment(t *testing.T, scenario, strategy string) {
	dir := t.TempDir()
	metrics := replayMetrics{Scenario: scenario, Strategy: strategy, Model: "fixture"}
	switch strategy {
	case "same_model":
		metrics.WorkerModel = "fixture"
	case "different_model":
		metrics.WorkerModel = "second"
	}
	tasks := []string{"worker"}
	var files []string
	switch scenario {
	case "lookup":
		writeTestFile(t, dir, "config.txt", "region = pacific\n")
	case "cross_module":
		for _, folder := range []string{"api", "storage"} {
			if err := os.Mkdir(filepath.Join(dir, folder), 0700); err != nil {
				t.Fatal(err)
			}
		}
		writeTestFile(t, dir, "api/routes.txt", "login => storage/users.txt\n")
		writeTestFile(t, dir, "storage/users.txt", "login key = primary_email\n")
	case "artifact":
		files = []string{"report.json"}
	case "shared_dir":
		tasks = []string{"left", "right"}
		files = []string{"left.json", "right.json"}
	}
	var calls, workers atomic.Int32
	var first atomic.Int64
	var start time.Time
	defer func() {
		metrics.Calls = calls.Load()
		metrics.DurationUS, metrics.FirstResultUS = time.Since(start).Microseconds(), first.Load()
		metrics.Passed = !t.Failed()
		raw, err := json.Marshal(metrics)
		if err != nil {
			t.Error(err)
			return
		}
		t.Logf("delegation_replay %s", raw)
	}()
	barrier := make(chan struct{})
	runWork := func(outputs []string, name string, child bool) (*model.Response, error) {
		step := len(outputs)
		read := func(path string) *model.Response { return toolReply("read", map[string]string{"path": path}, step+1) }
		shell := func(command string) *model.Response {
			return toolReply("shell", map[string]string{"command": command}, step+1)
		}
		switch scenario {
		case "lookup":
			if step == 0 {
				return read("config.txt"), nil
			}
			if !strings.Contains(outputs[0], "pacific") {
				return nil, fmt.Errorf("lookup %s", outputs[0])
			}
		case "cross_module":
			if step == 0 {
				return read("api/routes.txt"), nil
			}
			if !strings.Contains(outputs[0], "storage/users.txt") {
				return nil, fmt.Errorf("source %s", outputs[0])
			}
			if step == 1 {
				return read("storage/users.txt"), nil
			}
			if !strings.Contains(outputs[1], "primary_email") {
				return nil, fmt.Errorf("target %s", outputs[1])
			}
		case "artifact", "shared_dir":
			work := files
			if child && scenario == "shared_dir" {
				work = []string{name + ".json"}
			}
			if step > 0 && !strings.Contains(outputs[step-1], "Exit 0") {
				return nil, fmt.Errorf("command: %s", outputs[step-1])
			}
			if step < len(work)*2 {
				file := work[step/2]
				literal := `{"result":"` + file + `"}`
				if step%2 == 0 {
					return shell("printf '%s\\n' '" + literal + "' >> " + file), nil
				}
				return shell("grep -Fx '" + literal + "' " + file), nil
			}
		}
		first.CompareAndSwap(0, time.Since(start).Microseconds())
		return demoText(scenario + " verified"), nil
	}
	fixture := func(alias string) fixtureModel {
		return fixtureModel{reply: func(call model.Call) (*model.Response, error) {
			calls.Add(1)
			outputs := taskToolOutputs(call.Prompt)
			body := contextText(call.Prompt)
			child := strings.Contains(body, "<task_assignment>")
			if child {
				if alias != metrics.WorkerModel {
					return nil, fmt.Errorf("worker used %q", alias)
				}
				if len(outputs) == 0 && workers.Add(1) == int32(len(tasks)) {
					close(barrier)
				}
				select {
				case <-barrier:
				case <-time.After(4 * time.Second):
					return nil, errors.New("workers did not overlap")
				}
				for _, task := range tasks {
					if strings.Contains(body, `"Name":"`+task+`"`) {
						return runWork(outputs, task, true)
					}
				}
				return nil, errors.New("missing worker brief")
			}
			if alias != metrics.Model {
				return nil, fmt.Errorf("unexpected parent model %q", alias)
			}
			if strategy == "direct" {
				return runWork(outputs, "", false)
			}
			n := len(outputs)
			if n == 0 {
				result := &model.Response{FinishReason: model.FinishReasonToolCalls}
				for i, name := range tasks {
					args := map[string]any{"name": name, "role": "general", "task": "job-" + name, "model": metrics.WorkerModel}
					if scenario == "artifact" {
						args["acceptance"] = []string{"valid artifact"}
					}
					result.Content = append(result.Content, toolReply("clara__subagent__spawn", args, i+1).Content...)
				}
				return result, nil
			}
			if n < len(tasks) {
				return nil, fmt.Errorf("missing launch receipt %+v", outputs)
			}
			for i, text := range outputs[len(tasks):] {
				var got subagent.Info
				if err := json.Unmarshal([]byte(text), &got); err != nil {
					return nil, fmt.Errorf("worker output %q: %w", text, err)
				}
				if got.Result != scenario+" verified" || got.Status != "completed" || got.Report == nil {
					return nil, fmt.Errorf("unexpected worker output %q", text)
				}
				if scenario == "artifact" {
					if i == 0 && n == 2 {
						review := subagent.Review{ReportID: got.Report.ID, Verdict: "passed", Checks: []subagent.Check{{Kind: "test", CallID: "call_2", Criterion: "valid artifact", Outcome: "passed", Evidence: "Exact JSON line matched by grep"}}}
						return toolReply("clara__subagent__wait", map[string]any{"target": tasks[0], "review": review}, n+1), nil
					}
					if i > 0 && got.Report.Review != "passed" {
						return nil, errors.New("missing evidence verdict")
					}
				}
			}
			if n < 2*len(tasks) {
				return toolReply("clara__subagent__wait", map[string]string{"target": tasks[n-len(tasks)]}, n+1), nil
			}
			return demoText(scenario + " verified"), nil
		}}
	}
	c, _ := testHost(t, dir, fixture(metrics.Model))
	c.Host.Models = func(_ context.Context, alias string) (model.LanguageModel, error) { return fixture(alias), nil }
	start = time.Now()
	result := finish(t, c, prompt.Execute, "Execute the "+scenario+" fixture")
	for _, step := range result.Steps {
		for _, part := range step.Content {
			if call, ok := part.(model.ToolCallContent); ok && call.ToolName == "clara__subagent__send" {
				metrics.Rework++
			}
		}
	}
	for _, file := range files {
		raw, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Error(err)
			continue
		}
		metrics.SideEffects += strings.Count(string(raw), "\n")
		if string(raw) != (`{"result":"` + file + `"}` + "\n") {
			t.Errorf("unexpected file %q: %s", file, raw)
		}
	}
	if result.Response.Content.Text() != scenario+" verified" || first.Load() == 0 || metrics.SideEffects != len(files) || (strategy == "direct" && workers.Load() != 0) || (strategy != "direct" && int(workers.Load()) != len(tasks)) {
		t.Errorf("replay outcome %q workers %d effects %d", result.Response.Content.Text(), workers.Load(), metrics.SideEffects)
	}
}

func TestTaskSourceUsesCurrentSession(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	const original = "Only change login"
	finish(t, c, prompt.Execute, original)
	pos, err := c.Store.LatestUserMessage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ref := subagent.DecisionSource{Message: fmt.Sprintf("%s:%d", pos.TurnID, pos.Sequence), Kind: "correction"}
	quote, err := c.taskSource(t.Context(), ref)
	if err != nil || quote.Text != original || quote.Role != "user" || quote.Owner != c.Store.Meta().ID {
		t.Fatalf("quote %+v %v", quote, err)
	}
	ref.Message = "foreign:" + fmt.Sprint(pos.Sequence)
	if _, err := c.taskSource(t.Context(), ref); err == nil {
		t.Fatal("foreign quote accepted")
	}
}
