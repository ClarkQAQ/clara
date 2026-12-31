package conversation_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/questionwait"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/pkg/model"
	questiontool "clara/pkg/tool/question"
)

func TestBranchAtQuestion(t *testing.T) {
	agenttest.ForEachBranchDatabase(t, checkBranchAtQuestion)
}

func checkBranchAtQuestion(t *testing.T, s *agent.Service) {
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	const prompt = "QUESTION_UI_TEST SYNC"
	agenttest.SubmitTest(t, s, chat.ID, prompt, "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if err := s.Execution.Run(ctx, j); err != nil {
		t.Fatal(err)
	}
	pending, err := agenttest.PendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending questions: %v, %v", pending, err)
	}
	point := chats.QuestionMessage(pending[0])
	answers := map[string]string{"color": "Green", "preference": "exclude this answer"}
	if err := s.Conversations.Answer(ctx, "one", chat.ID, j.Turn, pending[0].ID, answers); err != nil {
		t.Fatal(err)
	}
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Branch(ctx, "one", agenttest.OrdinaryTest(t, s).ID, "", point.Key); err == nil {
		t.Fatal("accepted a question from a different conversation")
	}
	if _, err := s.Conversations.Branch(ctx, "one", chat.ID, "", "question:bad"); err == nil {
		t.Fatal("accepted an invalid question ID")
	}
	check := func(c *ent.Conversation) {
		t.Helper()
		want := []string{"user:" + prompt, "assistant:" + point.Body}
		if got := agenttest.Transcript(t, s, c.ID); !slices.Equal(got, want) {
			t.Fatalf("branch messages = %q, want %q", got, want)
		}
		seed := string(c.Seed)
		if !strings.Contains(seed, "Describe your preference.") || strings.Contains(seed, answers["preference"]) || strings.Contains(seed, "Answers received.") {
			t.Fatalf("incorrect history at question: %s", seed)
		}
		agenttest.CountTest(t, 0, s.DB.QuestionWait.Query().Where(questionwait.ConversationIDEQ(c.ID)))
		rows := s.DB.Message.Query().Where(message.ConversationIDEQ(c.ID)).AllX(ctx)
		if len(rows) != 2 || rows[0].DisplayGroupID == "" || rows[0].DisplayGroupID != rows[1].DisplayGroupID {
			t.Fatalf("question and input must share an inherited group: %v", rows)
		}
	}
	for _, fallback := range []bool{false, true} {
		if fallback {
			if err := s.DB.Run.UpdateOneID(j.Turn).ClearCheckpoint().Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		branch, err := s.Conversations.Branch(ctx, "one", chat.ID, "", point.Key)
		if err != nil {
			t.Fatal(err)
		}
		check(branch)
		key := chatlog.BranchMessageKey(branch.ID, point.Key)
		agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.IDEQ(branch.BranchAfterMessageSequence),
			message.KeyEQ(key), message.TurnIDEQ(""), message.CreatedAtEQ(point.CreatedAt)))
		next, err := s.Conversations.Branch(ctx, "one", branch.ID, "", key)
		if err != nil {
			t.Fatal(err)
		}
		check(next)
	}
	agenttest.CountTest(t, 3, s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID)))
}

func TestBranchAtLegacyQuestionExcludesSameTurnReply(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "ask", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	state := agenttest.StartedContinueFixture(t, s, j)
	request, err := legacyQuestion(s, ctx, j, "call", []questiontool.Question{{ID: "color", Text: "Which color?"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Answer(ctx, "one", chat.ID, j.Turn, request.Sequence, map[string]string{"color": "Blue"}); err != nil {
		t.Fatal(err)
	}
	state.Final = "later reply"
	state.History = append(state.History, model.NewUserMessage("Blue"))
	if err := s.Execution.Finish(ctx, j, state, "completed", ""); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Conversations.Branch(ctx, "one", chat.ID, "", fmt.Sprintf("question:%d", request.Sequence))
	if err != nil {
		t.Fatal(err)
	}
	got := agenttest.Transcript(t, s, branch.ID)
	if !slices.Equal(got, []string{"user:ask", "assistant:Which color?"}) || strings.Contains(string(branch.Seed), "Blue") {
		t.Fatalf("branch crossed legacy question: %q, %s", got, branch.Seed)
	}
}
