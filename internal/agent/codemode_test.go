package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"clara/ent/cloud/event"
	"clara/internal/config"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
	"clara/pkg/model"
)

func TestCloudCodeModeResumesAfterQuestion(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testScriptConversation(t, testService(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		db, err := store.Initialize(t.Context(), store.Config{DataRoot: cfg.DataRoot, DatabaseURL: postgresfixture.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		testScriptConversation(t, testServiceWithDatabase(t, db, cfg))
	})
}

func testScriptConversation(t *testing.T, s *Service) {
	const script = `
const reports = await Promise.all(["first", "second"].map(name =>
  tools.clara.subagent.spawn({name, task:"Verify " + name, once:true,
    schema:{type:"object", properties:{ok:{type:"boolean"}},required:["ok"]}})))
if (reports.some(v=>!v.result?.ok)) throw Error(JSON.stringify(reports))
await tools.write({path:"report.md",content:"checked twice\n"})
await tools.clara.terminal.open({name:"dev",command:"echo started >> audit.txt; export CHECK=done"})
const answers = await tools.request_user_input({questions:[{id:"go",text:"Continue?"}]})
const roster = await tools.clara.subagent.list({archived:true})
if (roster.agents.length!==2 || roster.agents.some(x=>!x.archived || !x.conversation)) throw Error(JSON.stringify(roster))
const first = await tools.clara.subagent.answer({name:"first"})
if (!first.result) throw Error(JSON.stringify(first))
const frame=await tools.clara.terminal.send({window:"dev",keys:["echo $CHECK","Enter"]})
return [answers[0].answer,frame.output,await tools.read({path:"audit.txt"})]`
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	var children, parents atomic.Int32
	language := &capturedPromptModel{reply: func(_ context.Context, c model.Call, _ int) (model.StreamResponse, error) {
		finish := model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}
		if slices.ContainsFunc(c.Tools, func(x model.Tool) bool { return x.GetName() == "reply" }) {
			child := children.Add(1)
			return residentPartsStream(model.StreamPart{Type: model.StreamPartTypeToolCall, ID: fmt.Sprintf("reply-%d", child), ToolCallName: "reply", ToolCallInput: `{"ok":true}`}, finish), nil
		}
		if parents.Add(1) == 1 {
			if len(c.Tools) != 6 {
				return nil, fmt.Errorf("direct tools: %d", len(c.Tools))
			}
			return residentPartsStream(model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "reports", ToolCallName: "codemode", ToolCallInput: script}, finish), nil
		}
		for _, m := range slices.Backward(c.Prompt) {
			for _, p := range m.Content {
				if r, ok := model.AsMessagePart[model.ToolResultPart](p); ok {
					body, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](r.Output)
					if !ok || !strings.Contains(body.Text, "proceed") || !strings.Contains(body.Text, "done") || strings.Count(body.Text, "started") != 1 {
						return nil, fmt.Errorf("unexpected resumed output: %+v", r.Output)
					}
					return residentTextStream("complete"), nil
				}
			}
		}
		return nil, fmt.Errorf("missing script result")
	}}
	s.Model = language
	submitTest(t, s, chat.ID, "Run both checks", "steer")
	j := nextJob(t, s, chat.ID)
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	s.closeTerminals()
	restarted := New(s.DB, s.Blobs, s.Devices, language, s.MaxTurns, s.Log)
	defer restarted.closeTerminals()
	pending, err := pendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%d children=%d parents=%d error=%v", len(pending), children.Load(), parents.Load(), err)
	}
	var questions []question
	if err := json.Unmarshal([]byte(pending[0].Body), &questions); err != nil || len(questions) != 1 {
		t.Fatalf("pending question %v: %v", questions, err)
	}
	if err := restarted.Answer(ctx, "one", chat.ID, j.turn, pending[0].ID, map[string]string{questions[0].ID: "proceed"}, QuestionAnswerOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := restarted.run(ctx, nextJob(t, restarted, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if children.Load() != 2 || parents.Load() != 2 {
		t.Fatalf("children=%d parents=%d", children.Load(), parents.Load())
	}
	events, err := s.DB.Event.Query().Where(event.KindEQ("tool.call")).All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	var scriptID string
	for _, e := range events {
		var a ToolActivity
		if err := json.Unmarshal([]byte(e.Body), &a); err != nil {
			t.Fatal(err)
		}
		if e.TurnID == j.turn {
			if scriptID == "" {
				scriptID = a.ScriptID
			}
			if scriptID == "" || a.ScriptID != scriptID || a.CallID == "" || (a.Name == "codemode") != (a.ParentCallID == "") {
				t.Fatalf("unlinked script after resumption: %+v", a)
			}
		}
		count[a.Name]++
	}
	for name, n := range map[string]int{"clara__subagent__spawn": 2, "write": 1, "clara__terminal__open": 1, "clara__terminal__send": 1} {
		if count[name] != n {
			t.Errorf("tool counts %+v", count)
		}
	}
}
