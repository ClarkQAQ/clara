package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"clara/ent/cloud/message"
	"clara/pkg/model"
)

func TestDemoGeneratesScriptCallsOnlyWithTools(t *testing.T) {
	call := model.Call{Prompt: model.Prompt{model.NewUserMessage("PLAN_TEST")}}
	reply, err := (Demo{}).Generate(t.Context(), call)
	if err != nil || len(reply.Content.ToolCalls()) != 0 {
		t.Fatalf("tool-free reply = %+v, err = %v", reply, err)
	}
	call.Tools = []model.Tool{model.FunctionTool{Name: "codemode"}}
	call.ScriptTools = []model.Tool{model.FunctionTool{Name: "list"}, model.FunctionTool{Name: "stat"}}
	reply, err = (Demo{}).Generate(t.Context(), call)
	if err != nil || len(reply.Content.ToolCalls()) != 2 {
		t.Fatalf("plan reply = %+v, err = %v", reply, err)
	}
	for i, action := range reply.Content.ToolCalls() {
		var input struct{ Code string }
		name := call.ScriptTools[i].GetName()
		if action.ToolName != "codemode" || json.Unmarshal([]byte(action.Input), &input) != nil ||
			!strings.Contains(input.Code, `tools["`+name+`"]`) {
			t.Errorf("expected a script for %s, got %+v", name, action)
		}
	}
}

func TestDemoHTMLFile(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	personal, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	var previous string
	for _, chat := range []string{ordinaryTest(t, s).ID, personal.ID} {
		if _, err := s.Submit(ctx, "one", chat, SubmitInput{Text: "HTML_FILE_TEST", Mode: "steer", RequestID: chat}); err != nil {
			t.Fatal(err)
		}
		j := nextJob(t, s, chat)
		if chat == personal.ID {
			err = s.execute(ctx, j, s.Clara.stream, s.Clara.checkReply)
		} else {
			err = s.run(ctx, j)
		}
		if err != nil {
			t.Fatal(err)
		}
		replies := s.DB.Message.Query().Where(message.TurnIDEQ(j.turn), message.RoleEQ("assistant"))
		row, err := replies.Clone().Where(message.AttachmentNotNil()).Only(ctx)
		if err != nil {
			t.Fatalf("%s attachment: %v, history = %q", j.kind, err, transcript(t, s, chat))
		}
		file, err := MessageFile(row)
		if err != nil || file == nil || !strings.HasSuffix(file.Name, ".html") || file.Name == previous {
			t.Fatalf("%s invalid attachment: %+v, %v", j.kind, file, err)
		}
		previous = file.Name
		body, err := s.workspaceNamespace(j).Read(ctx, file.Path)
		if err != nil || string(body) != demoTide {
			t.Fatalf("%s attachment content mismatch: %v", j.kind, err)
		}
		if chat == personal.ID {
			if row.ChannelID != "web" || row.DeliveryState != "delivered" || file.SendType != "file" {
				t.Fatalf("unexpected personal delivery: %s, %s, %s", row.ChannelID, row.DeliveryState, file.SendType)
			}
			countTest(t, 1, replies)
			continue
		}
		reply, err := replies.Where(message.AttachmentIsNil()).Only(ctx)
		if err != nil || !strings.Contains(reply.Body, "["+file.Name+"](attachment:"+row.Key+")") {
			t.Fatalf("missing file_send link in reply: %+v, %v", reply, err)
		}
	}
}

func TestDemoInteractiveReplies(t *testing.T) {
	s := testService(t)
	chat := ordinaryTest(t, s)
	reply := func(input string) string {
		t.Helper()
		submitTest(t, s, chat.ID, input, "steer")
		if err := s.run(t.Context(), nextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		history := transcript(t, s, chat.ID)
		return history[len(history)-1]
	}
	blocks := strings.Split(reply("UI_TEST"), "```clara-ui\n")
	if len(blocks) != 3 {
		t.Fatalf("expected separate chart and form: %q", blocks)
	}
	for _, block := range blocks[1:] {
		body, _, closed := strings.Cut(block, "\n```")
		if !closed || !json.Valid([]byte(body)) {
			t.Fatalf("malformed component: %q", block)
		}
	}
	code := reply("HTML_CODE_TEST")
	if !strings.Contains(code, "```html\n") || strings.Contains(code, "clara-html") {
		t.Fatalf("expected a regular code example: %q", code)
	}
}

func TestDemoHTMLStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		call := model.Call{
			Prompt:      model.Prompt{model.NewUserMessage("HTML_TEST")},
			Tools:       []model.Tool{model.FunctionTool{Name: "codemode"}},
			ScriptTools: []model.Tool{model.FunctionTool{Name: questionToolName}},
		}
		stream, err := (Demo{}).Stream(t.Context(), call)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		var reply strings.Builder
		var chunks int
		var finished bool
		for part := range stream {
			switch part.Type {
			case model.StreamPartTypeTextDelta:
				if !utf8.ValidString(part.Delta) {
					t.Fatal("invalid UTF-8 in stream")
				}
				chunks++
				reply.WriteString(part.Delta)
			case model.StreamPartTypeFinish:
				finished = part.FinishReason == model.FinishReasonStop
			}
		}
		if !finished || chunks < 2 || time.Since(start) < 4*time.Second {
			t.Fatalf("invalid HTML stream with %d chunks over %s", chunks, time.Since(start))
		}
		if reply.String() != demoHTML || !strings.HasSuffix(reply.String(), "</html>\n```") {
			t.Fatal("HTML reply was truncated")
		}
	})
}

func TestDemoHTMLStreamCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	chunks := 0
	complete := streamDemoText(ctx, demoHTML, func(part model.StreamPart) bool {
		chunks++
		cancel()
		return true
	})
	if complete || chunks != 1 {
		t.Fatalf("stream continued after cancellation: complete=%t, chunks=%d", complete, chunks)
	}
}
