package toolset_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"clara/ent/cloud/event"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/activity"
	"clara/internal/selected/chat/cloud/host"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/postgresfixture"
	"clara/pkg/model"
	questiontool "clara/pkg/tool/question"
)

func TestCloudCodeModeQuestionResumeThroughResponses(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step := requests.Add(1)
		if step == 1 {
			const code = `const [reply] = await tools.clara__question__ask({questions:[{id:"go",text:"Continue?"}]}); return "resumed-" + reply.answer`
			agenttest.WriteToolStep(w, "responses", step, "codemode", host.PromptJSON(map[string]string{"code": code}))
			return
		}
		var request struct {
			Input []struct {
				Type, Name, Role, Output string
				CallID                   string `json:"call_id"`
				Content                  []struct{ Text string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var sequence []string
		for _, item := range request.Input {
			switch item.Type {
			case "function_call", "custom_tool_call":
				sequence = append(sequence, item.Name+":"+item.CallID)
			case "function_call_output", "custom_tool_call_output":
				sequence = append(sequence, "output:"+item.CallID)
				agenttest.RequirePromptText(t, item.Output, "Waiting for a user answer.")
			}
			if item.Role == "user" {
				for _, part := range item.Content {
					if strings.Contains(part.Text, "<send_user_message_question_reply>") {
						sequence = append(sequence, "answer")
					}
					if strings.Contains(part.Text, "<codemode_resume>") {
						sequence = append(sequence, "resume")
						agenttest.RequirePromptText(t, part.Text, "resumed-proceed")
					}
				}
			}
		}
		if !slices.Equal(sequence, []string{"codemode:call_1", "output:call_1", "answer", "resume"}) {
			t.Errorf("unexpected Responses input after question: %v", sequence)
		}
		agenttest.WriteToolStep(w, "responses", step, "", "")
	}))
	defer upstream.Close()
	agenttest.UseTestModelRelay(t, s, upstream.URL, "responses")
	chat := agenttest.OrdinaryTest(t, s)
	input := agenttest.SubmitTest(t, s, chat.ID, "Ask before continuing", "steer")
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	pending, err := agenttest.PendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending questions = %d, err = %v", len(pending), err)
	}
	if err := s.Conversations.Answer(ctx, "one", chat.ID, input.TurnID, pending[0].ID, map[string]string{"go": "proceed"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil || requests.Load() != 2 {
		t.Fatalf("requests = %d, err = %v", requests.Load(), err)
	}
}

func TestCloudCodeModeResumesAfterQuestion(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testScriptConversation(t, agenttest.New(t)) })
	t.Run("PostgreSQL", func(t *testing.T) {
		cfg := config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20}
		db, err := store.Initialize(t.Context(), store.Config{DataRoot: cfg.DataRoot, DatabaseURL: postgresfixture.DSN(t)})
		if err != nil {
			t.Fatal(err)
		}
		testScriptConversation(t, agenttest.TestServiceWithDatabase(t, db, cfg))
	})
}

func testScriptConversation(t *testing.T, s *agent.Service) {
	const script = `
const reports = await Promise.all(["first", "second"].map(name =>
  tools.clara.subagent.spawn({name, task:"Verify " + name, once:true,
    schema:{type:"object", properties:{ok:{type:"boolean"}},required:["ok"]}})))
if (reports.some(v=>!v.result?.ok)) throw Error(JSON.stringify(reports))
await tools.write({path:"report.md",content:"checked twice\n"})
await tools.clara__library__copy({from:"report.md",to:"audit.txt"})
const answers = await tools.clara__question__ask({questions:[{id:"go",text:"Continue?"}]})
const roster = await tools.clara.subagent.list({archived:true})
if (roster.agents.length!==2 || roster.agents.some(x=>!x.archived || !x.conversation)) throw Error(JSON.stringify(roster))
const first = await tools.clara.subagent.answer({name:"first"})
if (!first.result) throw Error(JSON.stringify(first))
await tools.clara__library__move({from:"audit.txt",to:"done.txt"})
return [answers[0].answer,await tools.read({path:"done.txt"})]`
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	var children, parents atomic.Int32
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, c model.Call, _ int) (model.StreamResponse, error) {
		finish := model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}
		if strings.Contains(agenttest.PromptLayerText(c, model.MessageRoleUser), "Return only a JSON object matching this schema") {
			children.Add(1)
			return agenttest.ResidentTextStream(`{"ok":true}`), nil
		}
		if parents.Add(1) == 1 {
			agenttest.CheckDirectTools(t, c, "codemode", "edit", "handoff", "read", "shell", "write")
			return agenttest.ResidentPartsStream(model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "reports", ToolCallName: "codemode", ToolCallInput: script}, finish), nil
		}
		for _, m := range slices.Backward(c.Prompt) {
			for _, p := range m.Content {
				if r, ok := model.AsMessagePart[model.ToolResultPart](p); ok {
					body, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](r.Output)
					if !ok || !strings.Contains(body.Text, "proceed") || strings.Count(body.Text, "checked twice") != 1 {

						return nil, fmt.Errorf("unexpected resumed output: %+v", r.Output)
					}
					return agenttest.ResidentTextStream("complete"), nil
				}
			}
		}
		return nil, fmt.Errorf("missing script result")
	}}
	s.Model = language
	agenttest.SubmitTest(t, s, chat.ID, "Run both checks", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	s.Terminals.Shutdown()
	restarted := agent.New(s.DB, s.Blobs, s.Devices, language, s.MaxTurns, s.Log)
	defer restarted.Terminals.Shutdown()
	pending, err := agenttest.PendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%d children=%d parents=%d error=%v", len(pending), children.Load(), parents.Load(), err)
	}
	var questions []questiontool.Question
	if err := json.Unmarshal([]byte(pending[0].Body), &questions); err != nil || len(questions) != 1 {
		t.Fatalf("pending question %v: %v", questions, err)
	}
	if err := restarted.Conversations.Answer(ctx, "one", chat.ID, j.Turn, pending[0].ID, map[string]string{questions[0].ID: "proceed"}, chats.QuestionAnswerOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := restarted.Execution.Run(ctx, agenttest.NextJob(t, restarted, chat.ID)); err != nil {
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
		var a activity.ToolActivity
		if err := json.Unmarshal([]byte(e.Body), &a); err != nil {
			t.Fatal(err)
		}
		if e.TurnID == j.Turn {
			if scriptID == "" {
				scriptID = a.ScriptID
			}
			if scriptID == "" || a.ScriptID != scriptID || a.CallID == "" || (a.Name == "codemode") != (a.ParentCallID == "") {
				t.Fatalf("unlinked script after resumption: %+v", a)
			}
		}
		count[a.Name]++
	}
	for name, n := range map[string]int{"clara__subagent__spawn": 2, "write": 1, "clara__library__copy": 1, "clara__library__move": 1} {
		if count[name] != n {
			t.Errorf("tool counts %+v", count)
		}
	}
}
