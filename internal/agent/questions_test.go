package agent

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
	"clara/pkg/model"
	"clara/pkg/tool"
)

func TestQuestionsMergeAndEndTurn(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat, err := s.Create(ctx, "one", "", false)
	if err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "ask", "steer")
	j := nextJob(t, s, chat.ID)
	language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "a", ToolCallName: tool.QuestionTool, ToolCallInput: `{"questions":[{"id":"x","text":"Choose","options":["A","B"]},{"id":"y","text":"Why?"}]}`},
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "skip", ToolCallName: "list", ToolCallInput: `{"path":"/"}`},
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "b", ToolCallName: tool.QuestionTool, ToolCallInput: `{"questions":[{"id":"x","text":"Other?"}]}`},
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "c", ToolCallName: tool.AsyncQuestionTool, ToolCallInput: `{"questions":[{"id":"x","text":"Async?"}]}`},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls, Usage: model.Usage{TotalTokens: 5}},
			), nil
		}
		results := questionTestResults(call)
		for _, key := range []string{"a", "b", "c"} {
			if r, ok := results[key].(model.ToolResultOutputContentText); !ok || !strings.Contains(r.Text, `"status":"posted"`) {
				t.Errorf("missing receipt %v", results)
			}
		}
		if _, ok := results["skip"].(model.ToolResultOutputContentError); !ok {
			t.Errorf("executed tool: %v", results)
		}
		user := promptLayerText(call, model.MessageRoleUser)
		if strings.Count(user, "<send_user_message_question_reply>") != 1 || strings.Count(user, "custom") != 1 || !strings.Contains(user, `"question":"Choose","answer":"A"`) || strings.Contains(user, "Why?") {
			t.Errorf("bad reply %s", user)
		}
		return residentTextStream("done"), nil
	}}
	s.Model = language
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 1 {
		t.Fatalf("calls %d", len(language.calls))
	}
	countTest(t, 1, s.DB.Run.Query().Where(run.StateEQ(run.StateCompleted)))
	restarted := New(s.DB, s.Blobs, s.Devices, language, s.MaxTurns, s.Log)
	pending, err := pendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 || pending[0].Kind != "question" {
		t.Fatalf("pending %v %v", pending, err)
	}
	var qs []question
	if err := json.Unmarshal([]byte(pending[0].Body), &qs); err != nil || len(qs) != 4 || qs[0].ItemID == qs[2].ItemID {
		t.Fatalf("questions %v %v", qs, err)
	}
	for range 2 {
		if err := restarted.Answer(ctx, "one", chat.ID, j.turn, pending[0].ID, map[string]string{qs[0].ID: "A", qs[2].ID: "custom"}, QuestionAnswerOptions{SkippedIDs: []string{qs[1].ID, qs[3].ID}}); err != nil {
			t.Fatal(err)
		}
	}
	next := nextJob(t, restarted, chat.ID)
	if next.turn == j.turn {
		t.Fatal("reused completed turn")
	}
	if err := restarted.run(ctx, next); err != nil {
		t.Fatal(err)
	}
	if title, err := restarted.nextConversationTitleJob(ctx); err != nil || title.UserBody != "ask" || title.AssistantReply != "done" {
		t.Fatalf("title source %+v, %v", title, err)
	}
	countTest(t, 2, s.DB.Run.Query())
	countTest(t, 1, s.DB.Event.Query().Where(event.KindEQ("question.answered")))
	if usage, err := monthUsage(ctx, s.DB.Client, "one"); err != nil || usage != 5 {
		t.Fatalf("usage %v %v", usage, err)
	}
}

// Reproduce checkpoints from the old blocking implementation.
func (s *Service) legacyQuestion(ctx context.Context, j job, call string, questions []question) (questionRequest, error) {
	err := s.DB.Write(ctx, func(tx *ent.Tx) error {
		return postQuestions(ctx, s.DB, tx, j, &tool.QuestionBatch{ID: call, Sync: true, Questions: questions})
	})
	if err != nil {
		return questionRequest{}, err
	}
	return readQuestion(ctx, s.DB.Client, j.turn, call)
}

func pendingQuestionsForTest(ctx context.Context, client *ent.Client, conversation string) ([]*ent.Event, error) {
	return client.QuestionWait.Query().Where(questionwait.ConversationIDEQ(conversation), questionwait.ResolvedAtEQ(0)).
		QueryEvent().Order(event.ByID()).All(ctx)
}

func questionTestResults(call model.Call) map[string]model.ToolResultOutputContent {
	results := make(map[string]model.ToolResultOutputContent)
	for _, message := range call.Prompt {
		if message.Role != model.MessageRoleTool {
			continue
		}
		for _, part := range message.Content {
			if result, ok := model.AsMessagePart[model.ToolResultPart](part); ok {
				results[result.ToolCallID] = result.Output
			}
		}
	}
	return results
}

func TestAsyncQuestionContinuesWithUserMessageAfterEarlyAnswer(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "ask", "steer")
	j := nextJob(t, s, chat.ID)
	language := &capturedPromptModel{reply: func(ctx context.Context, call model.Call, step int) (model.StreamResponse, error) {
		switch step {
		case 1:
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "ask", ToolCallName: tool.AsyncQuestionTool, ToolCallInput: `{"questions":[{"id":"text","text":"What?"}]}`},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		case 2:
			pending, err := pendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
			if err != nil || len(pending) != 1 || pending[0].Kind != "question.async" {
				t.Fatalf("pending %v %v", pending, err)
			}
			if err := s.Answer(ctx, "one", chat.ID, j.turn, pending[0].ID, map[string]string{"text": "early"}); err != nil {
				t.Fatal(err)
			}
			return residentPartsStream(model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "list", ToolCallName: "list", ToolCallInput: `{"path":"/"}`}, model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls}), nil
		}
		if !strings.Contains(promptLayerText(call, model.MessageRoleUser), `"question":"What?","answer":"early"`) {
			t.Error("missing async reply")
		}
		return residentTextStream("done"), nil
	}}
	s.Model = language
	if err := s.run(ctx, j); err != nil || len(language.calls) != 3 {
		t.Fatalf("steps=%d err=%v", len(language.calls), err)
	}
	countTest(t, 1, s.DB.Run.Query())
}

func TestQuestionAnswerUTF8ByteLimits(t *testing.T) {
	limit := 32 << 10
	questions := []question{{ID: "q"}}
	for _, value := range []string{strings.Repeat("a", limit), strings.Repeat("中", limit/3) + "AB", strings.Repeat("🧭", limit/4)} {
		for _, size := range []int{limit - 1, limit, limit + 1} {
			answer := value
			if size < limit {
				answer = strings.Repeat("z", size)
			}
			if size > limit {
				answer += "x"
			}
			got, err := validateQuestionAnswers(questions, map[string]string{"q": answer}, QuestionAnswerOptions{}, limit)
			if size > limit && err == nil || size <= limit && (err != nil || got["q"] != answer) {
				t.Fatalf("at %d bytes: %v", size, err)
			}
		}
	}
}

func TestQuestionValidationAcceptsLargeGroupsAndChecksEveryChoice(t *testing.T) {
	var questions []question
	if tool.ValidateQuestions(questions) == nil {
		t.Fatal("empty question group accepted")
	}
	for i := range 9 {
		id := strconv.Itoa(i)
		questions = append(questions, question{ID: id, Text: id})
	}
	last := &questions[8]
	for i := range 17 {
		last.Options = append(last.Options, strconv.Itoa(i))
	}
	last.Recommended = last.Options[16]
	if err := tool.ValidateQuestions(questions); err != nil {
		t.Fatal(err)
	}
	last.Options = append(last.Options, " ")
	if tool.ValidateQuestions(questions) == nil {
		t.Fatal("empty trailing choice accepted")
	}
}

func TestRecoverQuestionBatchAndSkipAll(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "ask", "steer")
	j := nextJob(t, s, chat.ID)
	state := startedContinueFixture(t, s, j)
	state.StagedQuestionUsage = &model.Usage{TotalTokens: 7}
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: "first", ToolName: tool.AsyncQuestionTool, Input: `{"questions":[{"id":"a","text":"First"}]}`},
		model.ToolCallPart{ToolCallID: "second", ToolName: tool.QuestionTool, Input: `{"questions":[{"id":"b","text":"Second"}]}`},
	}}}
	state.saveToolResult(model.ToolResultPart{ToolCallID: "first", Output: model.ToolResultOutputContentText{Text: `{"status":"posted","question_id":"msg_a"}`}})
	if err := s.save(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	restarted := New(s.DB, s.Blobs, s.Devices, s.Model, s.MaxTurns, s.Log)
	if err := restarted.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	pending, err := pendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 || pending[0].Kind != "question" {
		t.Fatalf("pending %v %v", pending, err)
	}
	var qs []question
	if err := json.Unmarshal([]byte(pending[0].Body), &qs); err != nil || len(qs) != 2 || qs[0].ItemID != tool.QuestionItemID(tool.AsyncQuestionTool, "msg_a", 0) || qs[1].Text != "Second" {
		t.Fatalf("restored questions %v %v", qs, err)
	}
	for range 2 {
		if err := restarted.Answer(ctx, "one", chat.ID, j.turn, pending[0].ID, nil, QuestionAnswerOptions{SkippedIDs: []string{qs[0].ID, qs[1].ID}}); err != nil {
			t.Fatal(err)
		}
	}
	countTest(t, 1, s.DB.Run.Query().Where(run.StateEQ(run.StateCompleted)))
	countTest(t, 1, s.DB.Run.Query())
	countTest(t, 1, s.DB.Message.Query())
	countTest(t, 0, s.DB.QuestionWait.Query().Where(questionwait.ResolvedAtEQ(0)))
	countTest(t, 1, s.DB.Event.Query().Where(event.KindEQ("question.answered")))
	if usage, err := monthUsage(ctx, s.DB.Client, "one"); err != nil || usage != 7 {
		t.Fatalf("usage %d %v", usage, err)
	}
}
