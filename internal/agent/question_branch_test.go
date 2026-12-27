package agent

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/questionwait"
	"clara/pkg/model"
)

func TestBranchAtQuestion(t *testing.T) {
	forEachBranchDatabase(t, checkBranchAtQuestion)
}

func checkBranchAtQuestion(t *testing.T, s *Service) {
	ctx := t.Context()
	chat := ordinaryTest(t, s)
	const prompt = "QUESTION_UI_TEST SYNC"
	submitTest(t, s, chat.ID, prompt, "steer")
	j := nextJob(t, s, chat.ID)
	if err := s.run(ctx, j); err != nil {
		t.Fatal(err)
	}
	pending, err := pendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending questions: %v, %v", pending, err)
	}
	point := QuestionMessage(pending[0])
	answers := map[string]string{"color": "Green", "preference": "exclude this answer"}
	if err := s.Answer(ctx, "one", chat.ID, j.turn, pending[0].ID, answers); err != nil {
		t.Fatal(err)
	}
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Branch(ctx, "one", ordinaryTest(t, s).ID, "", point.Key); err == nil {
		t.Fatal("accepted a question from a different conversation")
	}
	if _, err := s.Branch(ctx, "one", chat.ID, "", "question:bad"); err == nil {
		t.Fatal("accepted an invalid question ID")
	}
	check := func(c *ent.Conversation) {
		t.Helper()
		want := []string{"user:" + prompt, "assistant:" + point.Body}
		if got := transcript(t, s, c.ID); !slices.Equal(got, want) {
			t.Fatalf("branch messages = %q, want %q", got, want)
		}
		seed := string(c.Seed)
		if !strings.Contains(seed, "Describe your preference.") || strings.Contains(seed, answers["preference"]) || strings.Contains(seed, "Answers received.") {
			t.Fatalf("incorrect history at question: %s", seed)
		}
		countTest(t, 0, s.DB.QuestionWait.Query().Where(questionwait.ConversationIDEQ(c.ID)))
		rows := s.DB.Message.Query().Where(message.ConversationIDEQ(c.ID)).AllX(ctx)
		if len(rows) != 2 || rows[0].DisplayGroupID == "" || rows[0].DisplayGroupID != rows[1].DisplayGroupID {
			t.Fatalf("question and input must share an inherited group: %v", rows)
		}
	}
	for _, fallback := range []bool{false, true} {
		if fallback {
			if err := s.DB.Run.UpdateOneID(j.turn).ClearCheckpoint().Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		branch, err := s.Branch(ctx, "one", chat.ID, "", point.Key)
		if err != nil {
			t.Fatal(err)
		}
		check(branch)
		key := branchMessageKey(branch.ID, point.Key)
		countTest(t, 1, s.DB.Message.Query().Where(message.IDEQ(branch.BranchAfterMessageSequence),
			message.KeyEQ(key), message.TurnIDEQ(""), message.CreatedAtEQ(point.CreatedAt)))
		next, err := s.Branch(ctx, "one", branch.ID, "", key)
		if err != nil {
			t.Fatal(err)
		}
		check(next)
	}
	countTest(t, 3, s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID)))
}

func TestBranchAtLegacyQuestionExcludesSameTurnReply(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	submitTest(t, s, chat.ID, "ask", "steer")
	j := nextJob(t, s, chat.ID)
	state := startedContinueFixture(t, s, j)
	request, err := s.legacyQuestion(ctx, j, "call", []question{{ID: "color", Text: "Which color?"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Answer(ctx, "one", chat.ID, j.turn, request.Sequence, map[string]string{"color": "Blue"}); err != nil {
		t.Fatal(err)
	}
	state.Final = "later reply"
	state.History = append(state.History, model.NewUserMessage("Blue"))
	if err := s.finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Branch(ctx, "one", chat.ID, "", fmt.Sprintf("question:%d", request.Sequence))
	if err != nil {
		t.Fatal(err)
	}
	got := transcript(t, s, branch.ID)
	if !slices.Equal(got, []string{"user:ask", "assistant:Which color?"}) || strings.Contains(string(branch.Seed), "Blue") {
		t.Fatalf("branch crossed legacy question: %q, %s", got, branch.Seed)
	}
}
