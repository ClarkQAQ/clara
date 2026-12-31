package demo_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	links "clara/internal/selected/chat/cloud/attachments"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/pkg/model"
)

func TestDemoGeneratesScriptCallsOnlyWithTools(t *testing.T) {
	call := model.Call{Prompt: model.Prompt{model.NewUserMessage("PLAN_TEST")}}
	reply, err := (demo.Fixture{}).Generate(t.Context(), call)
	if err != nil || len(reply.Content.ToolCalls()) != 0 {
		t.Fatalf("tool-free reply = %+v, err = %v", reply, err)
	}
	call.Tools = []model.Tool{model.FunctionTool{Name: "codemode"}}
	call.ScriptTools = []model.Tool{model.FunctionTool{Name: "clara__library__list"}, model.FunctionTool{Name: "clara__library__stat"}}
	reply, err = (demo.Fixture{}).Generate(t.Context(), call)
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
	s := agenttest.New(t)
	personal, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	var previous string
	for _, chat := range []string{agenttest.OrdinaryTest(t, s).ID, personal.ID} {
		if _, err := s.Conversations.Submit(ctx, "one", chat, chats.SubmitInput{Text: "HTML_FILE_TEST", Mode: "steer", RequestID: chat}); err != nil {
			t.Fatal(err)
		}
		j := agenttest.NextJob(t, s, chat)
		if chat == personal.ID {
			err = s.Execution.Execute(ctx, j, s.Execution.StreamResident, s.Execution.CheckReply)
		} else {
			err = s.Execution.Run(ctx, j)
		}
		if err != nil {
			t.Fatal(err)
		}
		replies := s.DB.Message.Query().Where(message.TurnIDEQ(j.Turn), message.RoleEQ("assistant"))
		if chat != personal.ID {
			reply := replies.OnlyX(ctx)
			links := links.LocalLink.FindAllStringSubmatch(reply.Body, -1)
			if len(links) != 1 || !strings.HasPrefix(links[0][1], "/files/") {
				t.Fatalf("missing local file link %q", reply.Body)
			}
			body, err := s.Workspace.WorkspaceNamespace(j).Read(ctx, links[0][1])
			if err != nil || string(body) != demo.DemoTide {
				t.Fatalf("linked HTML: %v", err)
			}
			continue
		}
		row, err := replies.Clone().Where(message.AttachmentNotNil()).Only(ctx)
		if err != nil {
			t.Fatalf("%s attachment: %v, history = %q", j.Kind, err, agenttest.Transcript(t, s, chat))
		}
		file, err := chatlog.MessageFile(row)
		if err != nil || file == nil || !strings.HasSuffix(file.Name, ".html") || file.Name == previous {
			t.Fatalf("%s invalid attachment: %+v, %v", j.Kind, file, err)
		}
		previous = file.Name
		body, err := s.Workspace.WorkspaceNamespace(j).Read(ctx, file.Path)
		if err != nil || string(body) != demo.DemoTide {
			t.Fatalf("%s attachment content mismatch: %v", j.Kind, err)
		}
		if row.ChannelID != "web" || row.DeliveryState != "delivered" || file.SendType != "file" {
			t.Fatalf("unexpected delivery: %s", row.DeliveryState)
		}
		agenttest.CountTest(t, 1, replies)
	}
}

func TestDemoInteractiveReplies(t *testing.T) {
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	reply := func(input string) string {
		t.Helper()
		agenttest.SubmitTest(t, s, chat.ID, input, "steer")
		if err := s.Execution.Run(t.Context(), agenttest.NextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		history := agenttest.Transcript(t, s, chat.ID)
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
			ScriptTools: []model.Tool{model.FunctionTool{Name: chats.QuestionToolName}},
		}
		stream, err := (demo.Fixture{}).Stream(t.Context(), call)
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
		if reply.String() != demo.DemoHTML || !strings.HasSuffix(reply.String(), "</html>\n```") {
			t.Fatal("HTML reply was truncated")
		}
	})
}

func TestDemoHTMLStreamCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	chunks := 0
	complete := demo.StreamDemoText(ctx, demo.DemoHTML, func(part model.StreamPart) bool {
		chunks++
		cancel()
		return true
	})
	if complete || chunks != 1 {
		t.Fatalf("stream continued after cancellation: complete=%t, chunks=%d", complete, chunks)
	}
}
