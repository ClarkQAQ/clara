package agent

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/event"
	"clara/internal/db/ent/questionwait"
	"clara/pkg/model"
)

func TestSynchronousQuestionSuspendsAndRestoresToolResult(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	chat := ordinaryTest(t, s)
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	submitTest(t, s, chat.ID, "\u8be2\u95ee\u540e\u7ee7\u7eed", "steer")
	j := nextJob(t, s, chat.ID)
	language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "sync-question", ToolCallName: questionToolName, ToolCallInput: "{\"questions\":[{\"id\":\"choice\",\"text\":\"\u9009\u62e9\",\"options\":[\"\u4e00\",\"\u4e8c\"]},{\"id\":\"text\",\"text\":\"\u4e3a\u4ec0\u4e48\uff1f\"}]}"},
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "not-dispatched", ToolCallName: questionToolName, ToolCallInput: "{\"questions\":[{\"id\":\"later\",\"text\":\"\u53e6\u4e00\u7ec4\u95ee\u9898\"}]}"},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls, Usage: model.Usage{TotalTokens: 5}},
			), nil
		}
		results := questionTestResults(call)
		if result, ok := results["sync-question"].(model.ToolResultOutputContentText); !ok || result.Text != "{\"choice\":\" \u81ea\u5b9a\u4e49\u7b54\u6848 \"}" {
			t.Errorf("recovered synchronous result = %v", results["sync-question"])
		}
		if _, ok := results["not-dispatched"].(model.ToolResultOutputContentError); !ok {
			t.Errorf("undispatched tool result = %v", results["not-dispatched"])
		}
		if strings.Contains(promptLayerText(call, model.MessageRoleUser), "\u81ea\u5b9a\u4e49\u7b54\u6848") {
			t.Error("synchronous answer was also sent as a user message")
		}
		return residentTextStream("\u5df2\u6536\u5230"), nil
	}}
	s.Model = language
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 1 {
		t.Fatalf("suspended run made %d model calls", len(language.calls))
	}
	restarted := New(s.DB, s.Blobs, s.Devices, language, s.MaxTurns, s.Log)
	pending, err := pendingQuestionsForTest(ctx, restarted.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 || pending[0].Kind != "question" {
		t.Fatalf("pending synchronous question = %v, %v", pending, err)
	}
	if runnable, err := runnableOrdinaryForTest(ctx, restarted.DB.Client); err != nil || len(runnable) != 0 {
		t.Fatalf("restarted service scheduled a waiting turn: %v, %v", runnable, err)
	}
	if err := restarted.run(ctx, j); err != nil || len(language.calls) != 1 {
		t.Fatalf("suspended run restarted without an answer: %v", err)
	}
	sequence := pending[0].ID
	answers := map[string]string{"choice": " \u81ea\u5b9a\u4e49\u7b54\u6848 "}
	options := QuestionAnswerOptions{SkippedIDs: []string{"text"}}
	if err := restarted.Answer(ctx, "one", chat.ID, j.turn, sequence, answers, options); err != nil {
		t.Fatal(err)
	}
	if err := restarted.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(language.calls) != 2 {
		t.Fatalf("answered run made %d model calls", len(language.calls))
	}
	if err := restarted.Answer(ctx, "one", chat.ID, j.turn, sequence, answers, options); err != nil {
		t.Fatalf("identical retry after completion: %v", err)
	}
	if usage, err := monthUsage(ctx, s.DB.Client, "one"); err != nil || usage != 5 {
		t.Fatalf("suspended step usage = %d, %v", usage, err)
	}
	if usage, err := readLatestContextUsage(ctx, s.DB.Client, chat.ID); err != nil || usage == nil ||
		usage.RunID != j.turn || usage.Calls != 2 || usage.ReportedCalls != 1 || usage.TotalTokens != 5 {
		t.Fatalf("suspended run observed usage = %+v, %v", usage, err)
	}
	countTest(t, 1, s.DB.Event.Query().Where(event.KindEQ("question.answered")))
}

func TestQuestionToolRequiresPlanForSynchronousWait(t *testing.T) {
	s := testService(t)
	ctx := t.Context()
	j := job{kind: "ordinary"}
	ask := s.questionTool(ctx, j, &model.Usage{})
	for _, input := range []string{
		"{\"questions\":[{\"id\":\"text\",\"text\":\"\u95ee\u9898\"}]}",
		"{\"timeout_ms\":0,\"questions\":[{\"id\":\"text\",\"text\":\"\u95ee\u9898\"}]}",
		"{\"timeout_ms\":-1,\"questions\":[{\"id\":\"text\",\"text\":\"\u95ee\u9898\"}]}",
	} {
		result, err := ask.Run(ctx, model.ToolCall{ID: "question", Name: questionToolName, Input: input})
		if err != nil || !result.IsError {
			t.Fatalf("execution accepted invalid question %s: %+v, %v", input, result, err)
		}
	}
	countTest(t, 0, s.DB.QuestionWait.Query())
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
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "\u53d1\u51fa\u5f02\u6b65\u95ee\u9898", "steer")
	j := nextJob(t, s, chat.ID)
	language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
		if step == 1 {
			return residentPartsStream(
				model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "async-question", ToolCallName: questionToolName, ToolCallInput: "{\"timeout_ms\":60000,\"questions\":[{\"id\":\"text\",\"text\":\"\u4f60\u60f3\u505a\u4ec0\u4e48\uff1f\"}]}"},
				model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
			), nil
		}
		result, ok := questionTestResults(call)["async-question"].(model.ToolResultOutputContentText)
		if !ok || !strings.Contains(result.Text, `"status":"posted"`) || strings.Contains(result.Text, "\u53bb\u6563\u6b65") {
			t.Errorf("async tool receipt = %v", result)
		}
		if !strings.Contains(promptLayerText(call, model.MessageRoleUser), "\u4f60\u60f3\u505a\u4ec0\u4e48\uff1f\n\n\u53bb\u6563\u6b65") {
			t.Error("early answer did not reach the model as quoted user text")
		}
		return residentTextStream("\u5df2\u6536\u5230\u5f02\u6b65\u7b54\u6848"), nil
	}}
	s.Model = language
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, j) }()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		pending, err := pendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 1 {
			if pending[0].Kind != "question.async" {
				t.Fatalf("unexpected pending question: %+v", pending)
			}
			if err := s.Answer(ctx, "one", chat.ID, j.turn, pending[0].ID, map[string]string{"text": "\u53bb\u6563\u6b65"}); err != nil {
				t.Fatal(err)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-poll.C:
		}
	}
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case err := <-done:
		if err != nil || len(language.calls) != 2 {
			t.Fatalf("early answer did not resume the existing run: %v", err)
		}
	}
}

func TestAsyncQuestionRecoveryUsesStoredDeadline(t *testing.T) {
	s := testService(t)
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "\u6062\u590d\u5f02\u6b65\u95ee\u9898", "steer")
	j := nextJob(t, s, chat.ID)

	initial, cancelInitial := context.WithCancel(t.Context())
	opened := make(chan struct{})
	s.Model = &capturedPromptModel{reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
		if step != 1 {
			t.Error("initial run made an unexpected model call")
		}
		return residentPartsStream(
			model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "async-restart", ToolCallName: questionToolName, ToolCallInput: "{\"timeout_ms\":60000,\"questions\":[{\"id\":\"text\",\"text\":\"\u5f85\u56de\u7b54\u7684\u95ee\u9898\"}]}"},
			model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
		), nil
	}}
	go func() {
		defer close(opened)
		_ = s.run(initial, j)
	}()
	defer func() {
		cancelInitial()
		<-opened
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var sequence int64
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for sequence == 0 {
		pending, err := pendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 1 {
			sequence = pending[0].ID
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-tick.C:
		}
	}
	cancelInitial()
	<-opened
	deadline := now() + 75
	if err := s.DB.QuestionWait.Update().Where(questionwait.EventSequenceEQ(sequence)).SetDeadlineMs(deadline).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	language := &capturedPromptModel{reply: func(_ context.Context, call model.Call, _ int) (model.StreamResponse, error) {
		if now() < deadline {
			t.Error("recovered run advanced before the stored deadline")
		}
		result, ok := questionTestResults(call)["async-restart"].(model.ToolResultOutputContentText)
		if !ok || !strings.Contains(result.Text, `"status":"posted"`) {
			t.Errorf("recovered async tool receipt = %v", result)
		}
		return residentTextStream("\u53ef\u4ee5\u7ee7\u7eed"), nil
	}}
	restarted := New(s.DB, s.Blobs, s.Devices, language, s.MaxTurns, s.Log)
	if err := restarted.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	pending, err := pendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 || pending[0].ID != sequence || now() < deadline {
		t.Fatalf("expired async question was not retained: %v, %v", pending, err)
	}
	if err := s.Answer(ctx, "one", chat.ID, j.turn, sequence, map[string]string{"text": "\u8fdf\u5230\u7684\u7b54\u6848"}); err != nil {
		t.Fatal(err)
	}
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
	var in questionInput
	if in.validate() == nil {
		t.Fatal("empty question group accepted")
	}
	for i := range 9 {
		id := strconv.Itoa(i)
		in.Questions = append(in.Questions, question{ID: id, Text: id})
	}
	last := &in.Questions[8]
	for i := range 17 {
		last.Options = append(last.Options, strconv.Itoa(i))
	}
	last.Recommended = last.Options[16]
	if err := in.validate(); err != nil {
		t.Fatal(err)
	}
	last.Options = append(last.Options, " ")
	if in.validate() == nil {
		t.Fatal("empty trailing choice accepted")
	}
}
