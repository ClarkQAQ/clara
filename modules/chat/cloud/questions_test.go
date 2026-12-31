package conversation_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/ent/cloud/questionwait"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/chat/cloud/usage"
	"clara/pkg/model"
	questiontool "clara/pkg/tool/question"
)

func TestQuestionsMergeAndEndTurn(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat, err := s.Conversations.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "ask", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	language := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return agenttest.ResidentPartsStream(
				agenttest.FixtureToolCall("a", questiontool.Ask, `{"questions":[{"id":"x","text":"Choose","options":["A","B"]},{"id":"y","text":"Why?"}]}`),
				agenttest.FixtureToolCall("skip", "list", `{"path":"/"}`),
				agenttest.FixtureToolCall("b", questiontool.Ask, `{"questions":[{"id":"x","text":"Other?"}]}`),
				agenttest.FixtureToolCall("c", questiontool.AskAsync, `{"questions":[{"id":"x","text":"Async?"}]}`),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls, Usage: model.Usage{TotalTokens: 5}},
			), nil
		}
		results := agenttest.QuestionTestResults(call)
		for _, key := range []string{"a", "b", "c"} {
			if r, ok := results[key+"/c1"].(model.ToolResultOutputContentText); !ok || !strings.Contains(r.Text, `"status":"posted"`) {
				t.Errorf("missing receipt %v", results)
			}
		}
		if _, ok := results["skip"].(model.ToolResultOutputContentError); !ok {
			t.Errorf("executed tool: %v", results)
		}
		user := agenttest.PromptLayerText(call, model.MessageRoleUser)
		if strings.Count(user, "<send_user_message_question_reply>") != 1 || strings.Count(user, "custom") != 1 || !strings.Contains(user, `"question":"Choose","answer":"A"`) || strings.Contains(user, "Why?") {
			t.Errorf("bad reply %s", user)
		}
		return agenttest.ResidentTextStream("done"), nil
	}}
	s.Model = language
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(language.Calls) != 1 {
		t.Fatalf("calls %d", len(language.Calls))
	}
	agenttest.CountTest(t, 1, s.DB.Run.Query().Where(run.StateEQ(run.StateCompleted)))
	restarted := agent.New(s.DB, s.Blobs, s.Devices, language, s.MaxTurns, s.Log)
	pending, err := agenttest.PendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 || pending[0].Kind != "question" {
		t.Fatalf("pending %v %v", pending, err)
	}
	var qs []questiontool.Question
	if err := json.Unmarshal([]byte(pending[0].Body), &qs); err != nil || len(qs) != 4 || qs[0].ItemID == qs[2].ItemID {
		t.Fatalf("questions %v %v", qs, err)
	}
	for range 2 {
		if err := restarted.Conversations.Answer(ctx, "one", chat.ID, j.Turn, pending[0].ID, map[string]string{qs[0].ID: "A", qs[2].ID: "custom"}, chats.QuestionAnswerOptions{SkippedIDs: []string{qs[1].ID, qs[3].ID}}); err != nil {
			t.Fatal(err)
		}
	}
	next := agenttest.NextJob(t, restarted, chat.ID)
	if next.Turn == j.Turn {
		t.Fatal("reused completed turn")
	}
	if err := restarted.Execution.Run(ctx, next); err != nil {
		t.Fatal(err)
	}
	if title, err := restarted.Titles.NextConversationTitleJob(ctx); err != nil || title.UserBody != "ask" || title.AssistantReply != "done" {
		t.Fatalf("title source %+v, %v", title, err)
	}
	agenttest.CountTest(t, 2, s.DB.Run.Query())
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.KindEQ("question.answered")))
	if usage, err := usage.MonthUsage(ctx, s.DB.Client, "one"); err != nil || usage != 5 {
		t.Fatalf("usage %v %v", usage, err)
	}
}

// Reproduce checkpoints from the old blocking implementation.
func legacyQuestion(s *agent.Service, ctx context.Context, j turnstate.Job, call string, questions []questiontool.Question) (chats.QuestionRequest, error) {
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		return chats.PostQuestions(ctx, s.DB, tx, j, &questiontool.Batch{ID: call, Sync: true, Questions: questions})
	})
	if err != nil {
		return chats.QuestionRequest{}, err
	}
	return chats.ReadQuestion(ctx, s.DB.Client, j.Turn, call)
}

func TestAsyncQuestionContinuesWithUserMessageAfterEarlyAnswer(t *testing.T) {
	s := agenttest.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "ask", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	language := &agenttest.CapturedPromptModel{Reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return agenttest.ResidentPartsStream(
				agenttest.FixtureToolCall("ask", questiontool.AskAsync, `{"questions":[{"id":"text","text":"What?"}]}`),
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		case 2:
			pending, err := agenttest.PendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
			if err != nil || len(pending) != 1 || pending[0].Kind != "question.async" {
				t.Fatalf("pending %v %v", pending, err)
			}
			if err := s.Conversations.Answer(ctx, "one", chat.ID, j.Turn, pending[0].ID, map[string]string{"text": "early"}); err != nil {
				t.Fatal(err)
			}
			return agenttest.ResidentPartsStream(agenttest.FixtureToolCall("list", "list", `{"path":"/"}`), model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		}
		if !strings.Contains(agenttest.PromptLayerText(call, model.MessageRoleUser), `"question":"What?","answer":"early"`) {
			t.Error("missing async reply")
		}
		return agenttest.ResidentTextStream("done"), nil
	}}
	s.Model = language
	if err := s.Execution.Run(ctx, j); err != nil || len(language.Calls) != 3 {
		t.Fatalf("steps=%d err=%v", len(language.Calls), err)
	}
	agenttest.CountTest(t, 1, s.DB.Run.Query())
}

func TestQuestionAnswerUTF8ByteLimits(t *testing.T) {
	limit := 32 << 10
	questions := []questiontool.Question{{ID: "q"}}
	for _, value := range []string{strings.Repeat("a", limit), strings.Repeat("中", limit/3) + "AB", strings.Repeat("🧭", limit/4)} {
		for _, size := range []int{limit - 1, limit, limit + 1} {
			answer := value
			if size < limit {
				answer = strings.Repeat("z", size)
			}
			if size > limit {
				answer += "x"
			}
			got, err := chats.ValidateQuestionAnswers(questions, map[string]string{"q": answer}, chats.QuestionAnswerOptions{}, limit)
			if size > limit && err == nil || size <= limit && (err != nil || got["q"] != answer) {
				t.Fatalf("at %d bytes: %v", size, err)
			}
		}
	}
}

func TestQuestionValidationAcceptsLargeGroupsAndChecksEveryChoice(t *testing.T) {
	var questions []questiontool.Question
	if questiontool.Validate(questions) == nil {
		t.Fatal("empty question group accepted")
	}
	for i := range 9 {
		id := strconv.Itoa(i)
		questions = append(questions, questiontool.Question{ID: id, Text: id})
	}
	last := &questions[8]
	for i := range 17 {
		last.Options = append(last.Options, strconv.Itoa(i))
	}
	last.Recommended = last.Options[16]
	if err := questiontool.Validate(questions); err != nil {
		t.Fatal(err)
	}
	last.Options = append(last.Options, " ")
	if questiontool.Validate(questions) == nil {
		t.Fatal("empty trailing choice accepted")
	}
}

func TestRecoverOnlyPostedQuestionsAndSkipAll(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "ask", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state := agenttest.StartedContinueFixture(t, s, j)
	state.StagedQuestionUsage = &model.Usage{TotalTokens: 7}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: "first", ToolName: questiontool.AskAsync, Input: `{"questions":[{"id":"a","text":"First"}]}`},
		model.ToolCallPart{ToolCallID: "second", ToolName: questiontool.Ask, Input: `{"questions":[{"id":"b","text":"Second"}]}`},
		model.ToolCallPart{ToolCallID: "unposted", ToolName: questiontool.Ask, Input: `{"questions":[{"id":"c","text":"Never posted"}]}`},
	}}}
	state.SaveToolResult(model.ToolResultPart{ToolCallID: "first", Output: model.ToolResultOutputContentText{Text: `{"status":"posted","question_id":"msg_a"}`}})
	state.SaveToolResult(model.ToolResultPart{ToolCallID: "second", Output: model.ToolResultOutputContentText{Text: `{"status":"posted","question_id":"msg_b"}`}})
	if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	restarted := agent.New(s.DB, s.Blobs, s.Devices, s.Model, s.MaxTurns, s.Log)
	if err := restarted.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	pending, err := agenttest.PendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 || pending[0].Kind != "question" {
		t.Fatalf("pending %v %v", pending, err)
	}
	var qs []questiontool.Question
	if err := json.Unmarshal([]byte(pending[0].Body), &qs); err != nil || len(qs) != 2 || qs[0].ItemID != questiontool.ItemID(questiontool.AskAsync, "msg_a", 0) || qs[1].ItemID != questiontool.ItemID(questiontool.Ask, "msg_b", 0) {
		t.Fatalf("restored questions %v %v", qs, err)
	}
	for range 2 {
		if err := restarted.Conversations.Answer(ctx, "one", chat.ID, j.Turn, pending[0].ID, nil, chats.QuestionAnswerOptions{SkippedIDs: []string{qs[0].ID, qs[1].ID}}); err != nil {
			t.Fatal(err)
		}
	}
	agenttest.CountTest(t, 1, s.DB.Run.Query().Where(run.StateEQ(run.StateCompleted)))
	agenttest.CountTest(t, 1, s.DB.Run.Query())
	agenttest.CountTest(t, 1, s.DB.Message.Query())
	agenttest.CountTest(t, 0, s.DB.QuestionWait.Query().Where(questionwait.ResolvedAtEQ(0)))
	agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.KindEQ("question.answered")))
	if usage, err := usage.MonthUsage(ctx, s.DB.Client, "one"); err != nil || usage != 7 {
		t.Fatalf("usage %d %v", usage, err)
	}
}
