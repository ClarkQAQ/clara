package execution_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/inspection"
	"clara/internal/selected/chat/cloud/activity"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/model"
)

func TestScriptCommandTranscript(t *testing.T) {
	for _, protocol := range []string{"completions", "responses"} {
		t.Run(protocol, func(t *testing.T) {
			ctx := t.Context()
			s, _, _ := agenttest.SetupAgentSSHWorkspace(t, nil)
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				step := requests.Add(1)
				var payload struct {
					Tools []struct {
						Name     string
						Function struct{ Name string }
					}
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Error(err)
				}
				names := map[string]bool{}
				for _, entry := range payload.Tools {
					names[entry.Name] = true
					names[entry.Function.Name] = true
				}
				if !names["shell"] || !names["codemode"] || names["list"] || names["grep"] || names["clara__terminal__open"] {
					t.Errorf("request %d declared %v", step, names)
				}
				if step == 1 {
					raw, _ := json.Marshal(map[string]string{"code": `const r=await tools.shell({cwd:"sftp://fixture/",command:"echo fixture"}); return {exitCode:r.exitCode}`})
					agenttest.WriteToolStep(w, protocol, step, "codemode", string(raw))
					return
				}
				if strings.Contains(string(body), "fixture SSH exec") || strings.Contains(string(body), "shell_output") || !strings.Contains(string(body), "exitCode") || !strings.Contains(string(body), `exitCode\":0`) {
					t.Errorf("expected the script result alone in request %d: %s", step, body[max(0, len(body)-450):])
				}
				agenttest.WriteToolStep(w, protocol, step, "", "")
			}))
			defer upstream.Close()
			agenttest.UseTestModelRelay(t, s, upstream.URL, protocol)
			chat := agenttest.OrdinaryTest(t, s)
			agenttest.SubmitTest(t, s, chat.ID, "Inspect the workspace", "steer")
			j := agenttest.NextJob(t, s, chat.ID)
			if err := s.Execution.Run(ctx, j); err != nil {
				t.Fatal(err)
			}
			agenttest.SubmitTest(t, s, chat.ID, "Read the result without running a script", "steer")
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			rows, err := s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindIn("tool.call", "tool.output")).Order(event.ByID()).All(ctx)
			if err != nil || requests.Load() != 3 || len(rows) != 2 {
				t.Fatalf("requests=%d calls=%d err=%v", requests.Load(), len(rows), err)
			}
			var root activity.ToolActivity
			for index, row := range rows {
				in, out, more, err := s.Inspection.ToolCallPage(ctx, "one", chat.ID, row.ID, 0)
				if err != nil || more || out.Status != "completed" || row.CreatedAt == 0 {
					t.Fatalf("step %d: %v %+v", index, err, out)
				}
				if index == 0 {
					root = in
					if in.Name != "codemode" || in.ParentCallID != "" || in.ScriptID == "" {
						t.Fatal(in)
					}
				} else if in.ScriptID != root.ScriptID || in.ParentCallID != root.CallID {
					t.Fatal(in)
				}
				if index == 1 && (in.Name != "shell" || strings.TrimSpace(out.Detail) != "fixture SSH exec" || out.Incomplete) {
					t.Fatalf("output %+v", out)
				}
			}
		})
	}
}

func TestLegacyCommandHistoryBytePages(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "inspect", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if _, err := s.Execution.Begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	limit := s.Blobs.Limits().OutputBytes
	for _, n := range []int{0, 16<<10 - 1, 16 << 10, 16<<10 + 1, 50 << 10, limit - 1, limit, limit + 1, 2*limit + 7} {
		body := strings.Repeat("x", n)
		if n > limit {
			body = body[:limit-1] + "界" + body[limit:]
		}
		ref, err := (inspection.Outputs{DB: s.DB, Conversation: chat.ID}).Put(ctx, body)
		if err != nil {
			t.Fatal(err)
		}
		sequence, err := s.Activity.RecordToolCall(ctx, j, model.ToolCallContent{ToolName: "bash", Input: "{}"})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			return activity.RecordToolResult(ctx, s.DB, tx, j, sequence, model.ToolResultContent{ToolName: "bash", Result: model.ToolResultOutputContentText{Text: "Exit 7"}, ClientMetadata: fmt.Sprintf(`{"bash_output":{"ref":%q,"exit_code":7,"bytes":%d}}`, ref, len(body))})
		}); err != nil {
			t.Fatal(err)
		}
		var read strings.Builder
		for {
			_, page, more, err := s.Inspection.ToolCallPage(ctx, "one", chat.ID, sequence, int64(read.Len()))
			if err != nil || !utf8.ValidString(page.Detail) || page.Status != "failed" || page.Incomplete || len(page.Detail) > limit || more && len(page.Detail) == 0 {
				t.Fatalf("size %d page at %d: %v", n, read.Len(), err)
			}
			read.WriteString(page.Detail)
			if page.Offset != int64(read.Len()) || more != (read.Len() < len(body)) {
				t.Fatalf("offset %d, more %v", page.Offset, more)
			}
			if !more {
				break
			}
		}
		if read.String() != body {
			t.Fatalf("size %d got %d", len(body), read.Len())
		}
	}
}

func TestDeliveryWithReusedScriptCallID(t *testing.T) {
	s, chat := agenttest.NewSkipReplyCase(t)
	agenttest.SubmitTest(t, s, chat, "First", "steer")
	j := agenttest.NextJob(t, s, chat)
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			agenttest.SubmitTest(t, s, chat, "Second", "steer")
		}
		if step > 2 {
			return agenttest.ResidentTextStream(""), nil
		}
		return agenttest.SkipReplyTestStep(agenttest.SkipReplyTestCall(t, "send", "clara__message__send", chatlog.SendOutput{Channel: "web", Text: fmt.Sprintf("Reply %d", step)})), nil
	}}
	s.Model = language
	if err := s.Execution.Execute(t.Context(), j, s.Execution.StreamResident, s.Execution.CheckReply); err != nil {
		t.Fatal(err)
	}
	agenttest.AssertSkipReplyTestComplete(t, s, j, language, 3, []string{"user:First", "assistant:Reply 1", "user:Second", "assistant:Reply 2"})
}

func TestInterruptedCommandOutput(t *testing.T) {
	for _, action := range []string{"stop", "restart"} {
		t.Run(action, func(t *testing.T) {
			s := agenttest.New(t)
			ctx := t.Context()
			chat := agenttest.OrdinaryTest(t, s)
			agenttest.SubmitTest(t, s, chat.ID, "run", "steer")
			j := agenttest.NextJob(t, s, chat.ID)
			if _, err := s.Execution.Begin(ctx, j); err != nil {
				t.Fatal(err)
			}
			seq, err := s.Activity.RecordToolCall(ctx, j, model.ToolCallContent{ToolCallID: "one", ToolName: "shell", Input: "{}"})
			if err != nil {
				t.Fatal(err)
			}
			var offset int64
			for _, chunk := range []string{"first\n", "末尾"} {
				if err := s.Events.EmitRunning(ctx, j, "tool.output", host.PromptJSON(activity.ToolActivity{Call: seq, Offset: offset, Delta: chunk})); err != nil {
					t.Fatal(err)
				}
				offset += int64(len(chunk))
			}
			if action == "stop" {
				if err := s.Conversations.Stop(ctx, "one", chat.ID, false); err != nil {
					t.Fatal(err)
				}
			} else if _, err := s.Execution.Begin(ctx, j); err != nil {
				t.Fatal(err)
			}
			_, out, more, err := s.Inspection.ToolCallPage(ctx, "one", chat.ID, seq, 0)
			if err != nil || out.Status != "interrupted" || !out.Incomplete || more || out.Detail != "first\n末尾" || out.Offset != offset {
				t.Fatalf("interrupted activity %+v: %v", out, err)
			}
			agenttest.CountTest(t, 0, s.DB.Event.Query().Where(event.TurnIDEQ(j.Turn), event.KindEQ("tool.output")))
		})
	}
}

func TestRecoverInterruptedStepFromScriptReceipt(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "write once", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	record := func(script, call string) int64 {
		seq, err := s.Activity.RecordToolCall(ctx, j, model.ToolCallContent{
			ToolCallID: call, ToolName: "write", ScriptID: script, ParentToolCallID: "parent",
			Input: `{"path":"report.txt","content":"file contents"}`,
		})
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	other := record("other", "one")
	one := record("current", "one")
	two := record("current", "two")
	state.Script = json.RawMessage(`{"id":"current","receipts":{"one":{"id":"one","name":"write"},"two":{"id":"two","name":"write","error":"write failed"}},"values":{"one":"written"}}`)
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error { return s.Activity.SettleOpenActivities(ctx, tx, j, state) }); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		seq            int64
		status, detail string
	}{{other, "interrupted", ""}, {one, "completed", "written"}, {two, "failed", "write failed"}} {
		in, out, err := s.Inspection.ToolCallDetails(ctx, "one", chat.ID, check.seq)
		if err != nil || in.Label != "report.txt" || out.Status != check.status || out.Detail != check.detail {
			t.Fatalf("call %d: %q %+v %v", check.seq, in.Label, out, err)
		}
	}
}

func TestCommandLivePageToSavedOutput(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "inspect", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if _, err := s.Execution.Begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	makeCall := func(name string) int64 {
		seq, err := s.Activity.RecordToolCall(ctx, j, model.ToolCallContent{ToolName: name, Input: `{"command":"test"}`})
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	one, two := makeCall("shell"), makeCall("shell")
	write := func(call, offset int64, text string) {
		if err := s.Events.EmitRunning(ctx, j, "tool.output", host.PromptJSON(activity.ToolActivity{Call: call, Offset: offset, Delta: text})); err != nil {
			t.Fatal(err)
		}
	}
	var body strings.Builder
	for range 35 {
		write(one, int64(body.Len()), "abc\n")
		body.WriteString("abc\n")
	}
	write(two, 0, "unrelated")
	padding := strings.Repeat("z", s.Blobs.Limits().OutputBytes-body.Len()-1)
	write(one, int64(body.Len()), padding)
	body.WriteString(padding)
	back := int64(body.Len())
	write(one, back, "界\n")
	body.WriteString("界\n")
	const end = "最后"
	write(one, int64(body.Len()), end)
	body.WriteString(end)
	input, first, more, err := s.Inspection.ToolCallPage(ctx, "one", chat.ID, one, 0)
	if err != nil || !more || first.Status != "running" || input.Detail == "" || first.Incomplete || first.Offset != back || first.Detail != body.String()[:back] {
		t.Fatalf("live page bytes %d, offset %d, more %t: %v", len(first.Detail), first.Offset, more, err)
	}
	input, live, more, err := s.Inspection.ToolCallPage(ctx, "one", chat.ID, one, back)
	if err != nil || more || input.Detail != "" || live.Incomplete || live.Detail != "界\n"+end || live.Offset != int64(body.Len()) {
		t.Fatalf("live continuation %+v: %v", live, err)
	}
	rejectOffsets := func() {
		for _, offset := range []int64{-1, back + 1, int64(body.Len()) + 1} {
			if _, _, _, err := s.Inspection.ToolCallPage(ctx, "one", chat.ID, one, offset); err == nil {
				t.Fatalf("accepted invalid byte offset %d", offset)
			}
		}
	}
	rejectOffsets()
	if _, _, _, err := s.Inspection.ToolCallPage(ctx, "two", chat.ID, one, 0); err == nil {
		t.Fatal("read another account's output")
	}
	ref, err := (inspection.Outputs{DB: s.DB, Conversation: chat.ID}).Put(ctx, body.String())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		return activity.RecordToolResult(ctx, s.DB, tx, j, one, model.ToolResultContent{ToolName: "shell", ClientMetadata: fmt.Sprintf(`{"shell_output":{"ref":%q,"bytes":%d,"exit_code":7}}`, ref, body.Len()), Result: model.ToolResultOutputContentText{Text: "Exit 7\n" + body.String()}})
	}); err != nil {
		t.Fatal(err)
	}
	_, saved, more, err := s.Inspection.ToolCallPage(ctx, "one", chat.ID, one, back)
	if err != nil || more || saved.Status != "failed" || saved.Preview != end || saved.Detail != live.Detail || saved.Offset != live.Offset {
		t.Fatalf("saved page %+v: %v", saved, err)
	}
	rejectOffsets()
	_, other, _, err := s.Inspection.ToolCallPage(ctx, "one", chat.ID, two, 0)
	if err != nil || other.Detail != "unrelated" || other.Status != "running" {
		t.Fatalf("parallel activity %+v: %v", other, err)
	}
}

func TestScriptActivityFailureWithOutput(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "inspect", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if _, err := s.Execution.Begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	seq, err := s.Activity.RecordToolCall(ctx, j, model.ToolCallContent{ToolName: "codemode", Input: `{"code":"throw Error()"}`})
	if err != nil {
		t.Fatal(err)
	}
	const text = "partial\nScript error: Error: boom\n at run"
	ref, err := (inspection.Outputs{DB: s.DB, Conversation: chat.ID}).Put(ctx, text)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		return activity.RecordToolResult(ctx, s.DB, tx, j, seq, model.ToolResultContent{ToolName: "codemode", ClientMetadata: fmt.Sprintf(`{"script_output_ref":%q,"script_output_bytes":%d}`, ref, len(text)), Result: model.ToolResultOutputContentError{Error: fmt.Errorf("%s\n[Full output: tools.read]", text)}})
	}); err != nil {
		t.Fatal(err)
	}
	_, saved, more, err := s.Inspection.ToolCallPage(ctx, "one", chat.ID, seq, 0)
	if err != nil || more || saved.Status != "failed" || saved.Detail != text || saved.Preview != "Error: boom" {
		t.Fatalf("failure %+v: %v", saved, err)
	}
}
