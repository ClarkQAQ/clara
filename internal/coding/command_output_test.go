package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	session "clara/internal/store/code"
	wire "clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestLiveCommandOutputAndHistory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	for _, kind := range []string{"shell", "codemode"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			body := strings.Repeat("末尾🙂\n", 5200) + "last"
			if err := os.WriteFile(filepath.Join(dir, "fixture"), []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			command := "printf 'first\\n'; while [ ! -e proceed ]; do sleep 0.04; done; cat fixture; exit 7"
			steps := 0
			c, host := testHost(t, dir, fixtureModel{reply: func(call model.Call) (*model.Response, error) {
				steps++
				if steps == 1 {
					args := map[string]any{"command": command, "timeout": 10}
					if kind == "codemode" {
						encoded, _ := json.Marshal(args)
						args = map[string]any{"code": fmt.Sprintf("await tools.read({path:'fixture', limit:1}); await tools.shell(%s); return 'checked'", encoded)}
					}
					response := toolReply(kind, args, 1)
					response.Content = append(model.ResponseContent{model.TextContent{Text: "Before."}}, response.Content...)
					return response, nil
				}
				if kind == "codemode" && strings.Contains(strings.Join(taskToolOutputs(call.Prompt), ""), "first\\n") {
					return nil, fmt.Errorf("incremental output leaked into script result")
				}
				return demoText("After."), nil
			}})
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			run, err := c.Start(ctx, prompt.Execute, "Inspect.", false)
			if err != nil {
				t.Fatal(err)
			}
			var cursor uint64
			for {
				event, err := c.Session.NextEvent(ctx, cursor)
				if err != nil {
					t.Fatal(err)
				}
				cursor = event.Sequence
				if strings.HasPrefix(event.Kind, "run.") && event.Kind != "run.started" {
					t.Fatalf("ended without live data: %s %s", event.Kind, event.Data)
				}
				var live session.ToolActivity
				if event.Kind != "tool.activity" || json.Unmarshal(event.Data, &live) != nil || live.Name != "shell" || live.Output == "" {
					continue
				}
				if !live.Active() || live.Output != "first\n" || live.OutputBytes != 6 {
					t.Fatalf("bad live command: %+v", live)
				}
				first, err := session.CommandOutput(ctx, host.Config.Home, live)
				if err != nil || first != live.Output {
					t.Fatalf("running log: %q %v", first, err)
				}
				turn := session.Turn{Cells: []session.Cell{{Tool: &live}}}
				page, err := host.acpCommandOutput(ctx, wire.Request{CallID: live.CallID, Offset: 1}, &turn)
				if err != nil || !page.Running || page.Text != first[1:] || page.NextOffset != len(first) {
					t.Fatalf("running page: %+v %v", page, err)
				}
				break
			}
			if err := os.WriteFile(filepath.Join(dir, "proceed"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = run.Wait(ctx); err != nil {
				t.Fatal(err)
			}
			turn, err := session.HistoryTurn(ctx, host.Config.Home, c.Session.ID(), run.ID)
			if err != nil {
				t.Fatal(err)
			}
			var calls []*session.ToolActivity
			for _, cell := range turn.Cells {
				if cell.Tool != nil {
					calls = append(calls, cell.Tool)
				}
			}
			if kind == "codemode" {
				if len(calls) != 3 || calls[0].CallCount != 2 || calls[0].ScriptID == "" || calls[0].Status != "succeeded" {
					t.Fatalf("script calls %#v", calls)
				}
				for _, child := range calls[1:] {
					if child.ParentToolCallID != calls[0].CallID || child.ScriptID != calls[0].ScriptID {
						t.Fatalf("unlinked call %+v", child)
					}
				}
				selected := session.DisplayToolActivity(host.Config.Home, *calls[1], true)
				if selected.Name != "read" || strings.Count(selected.Output, "末尾🙂") != 1 || !strings.Contains(selected.Output, "offset=2") {
					t.Fatal("read(limit) did not retain exactly the returned page")
				}
			} else if len(calls) != 1 {
				t.Fatalf("got %d direct calls", len(calls))
			}
			last := calls[len(calls)-1]
			if last.Status != "failed" || last.OutputIncomplete || last.OutputRef == "" || last.ExitCode == nil || *last.ExitCode != 7 {
				t.Fatalf("result %+v", last)
			}
			host.Config.Tools.OutputBytes = 1027
			var recovered strings.Builder
			for {
				page, err := host.acpCommandOutput(ctx, wire.Request{CallID: last.CallID, Offset: recovered.Len()}, turn)
				if err != nil || page.Running || page.Incomplete || page.Offset != recovered.Len() || page.NextOffset <= page.Offset {
					t.Fatalf("invalid page %#v %v", page, err)
				}
				recovered.WriteString(page.Text)
				if page.NextOffset == page.Bytes {
					break
				}
			}
			if recovered.String() != "first\n"+body {
				t.Fatalf("recovered %d bytes", recovered.Len())
			}
		})
	}
}

func TestLegacyShellOutputInACP(t *testing.T) {
	now := time.Now()
	var host Host
	host.Config.Home = t.TempDir()
	host.Config.Tools.OutputBytes = 4
	ref, err := session.New(host.Config.Home, session.Meta{}).Put(t.Context(), "界🙂")
	if err != nil {
		t.Fatal(err)
	}
	saved := session.NewToolActivity(model.ToolCallContent{ToolCallID: "old", ToolName: "bash", Input: `{"command":"exit 9"}`}, now)
	saved = saved.WithResult(model.ToolResultContent{
		ClientMetadata: fmt.Sprintf(`{"bash_output":{"ref":%q,"bytes":7,"exit_code":9,"incomplete":true}}`, ref),
	}, now)
	if !saved.Shell() || saved.ExitCode == nil || *saved.ExitCode != 9 || saved.Detail != "exit 9" {
		t.Fatalf("historical command: %+v", saved)
	}
	turn := session.Turn{Cells: []session.Cell{{Tool: &saved}}}
	for offset, want := range map[int]string{0: "界", 3: "🙂", 7: ""} {
		page, err := host.acpCommandOutput(t.Context(), wire.Request{CallID: "old", Offset: offset}, &turn)
		if err != nil || page.Running || !page.Incomplete || page.Bytes != 7 || page.Text != want || page.NextOffset != offset+len(want) {
			t.Fatalf("historical output: %+v %v", page, err)
		}
	}
	for _, offset := range []int{-1, 1, 5, 8} {
		_, err := host.acpCommandOutput(t.Context(), wire.Request{CallID: "old", Offset: offset}, &turn)
		if err == nil || !strings.Contains(err.Error(), "invalid output byte offset") {
			t.Fatalf("accepted invalid offset %d: %v", offset, err)
		}
	}
}

func TestScriptOutputHistoryAndPaging(t *testing.T) {
	const fullBytes = 36000
	for _, limit := range []string{"", "// @options: {\"max_output_tokens\":2}\n"} {
		t.Run(fmt.Sprintf("limited=%t", limit != ""), func(t *testing.T) {
			requests := 0
			c, h := testHost(t, t.TempDir(), fixtureModel{reply: func(call model.Call) (*model.Response, error) {
				requests++
				if requests == 1 {
					return toolReply("codemode", map[string]string{"code": limit + `return "界".repeat(12000)`}, 1), nil
				}
				if strings.Contains(strings.Join(taskToolOutputs(call.Prompt), ""), "read_output") != (limit != "") {
					t.Error("wrong model preview")
				}
				return demoText("Done."), nil
			}})
			finish(t, c, prompt.Execute, "Script result")
			turn, err := c.Store.ReadTurn(0)
			if err != nil {
				t.Fatal(err)
			}
			var activity *session.ToolActivity
			for _, cell := range turn.Cells {
				if cell.Tool != nil && cell.Tool.Name == "codemode" {
					activity = cell.Tool
				}
			}
			if activity == nil || activity.OutputBytes != fullBytes || activity.OutputRef == "" || activity.OutputIncomplete || strings.Contains(activity.Output, "read_output") {
				t.Fatal("missing original script output")
			}
			h.Config.Tools.OutputBytes = 4096
			var body strings.Builder
			for body.Len() < fullBytes {
				page, err := h.acpCommandOutput(t.Context(), wire.Request{CallID: activity.CallID, Offset: body.Len()}, &turn)
				if err != nil || page.NextOffset <= page.Offset || page.Bytes != fullBytes || page.Incomplete {
					t.Fatalf("script page at %d: %v", body.Len(), err)
				}
				body.WriteString(page.Text)
			}
			if body.String() != strings.Repeat("界", 12000) || requests != 2 {
				t.Fatal("script result changed or was replayed")
			}
		})
	}
}
