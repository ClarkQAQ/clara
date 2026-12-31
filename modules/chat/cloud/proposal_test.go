package conversation_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"clara/ent/cloud/message"
	"clara/internal/selected/agent/cloud/agenttest"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/composer"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/model"
	entsql "entgo.io/ent/dialect/sql"
)

func TestParseProposal(t *testing.T) {
	const block = "<proposed_plan>\n# \u5b9e\u65bd\n</proposed_plan>"
	proposal, ok := chats.ParseProposal("\u524d\u8a00\n\n" + block + "\n\n\u540e\u8bb0")
	if !ok || proposal != (chats.Proposal{Before: "\u524d\u8a00", Markdown: "# \u5b9e\u65bd", After: "\u540e\u8bb0"}) {
		t.Fatalf("unexpected proposal: %#v (%t)", proposal, ok)
	}
	for _, text := range []string{
		"```md\n" + block + "\n```",
		"~~~md\n" + block + "\n~~~",
		"    <proposed_plan>\n# \u5b9e\u65bd\n    </proposed_plan>",
		"<proposed_plan>\n# \u5b9e\u65bd",
		block + "\n" + block,
		"<proposed_plan>\n\n</proposed_plan>",
	} {
		if _, ok := chats.ParseProposal(text); ok {
			t.Errorf("accepted incomplete or quoted proposal %q", text)
		}
	}
}

func TestApprovePlanTransaction(t *testing.T) {
	ctx := context.Background()
	s := agenttest.New(t)
	chat, err := s.Conversations.Create(ctx, "one", "\u8ba1\u5212", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	const tail = "\u5b8c\u6574\u8ba1\u5212\u7684\u6700\u540e\u4e00\u884c"
	markdown := "# \u5b8c\u6574\u8ba1\u5212\n" + strings.Repeat("\u6b65\u9aa4\n", 1000) + tail
	makePlan := func(request string) string {
		t.Helper()
		turn, err := s.Conversations.Send(ctx, "one", chat.ID, "\u5236\u5b9a\u8ba1\u5212", "", request, "user")
		if err != nil {
			t.Fatal(err)
		}
		j := turnstate.Job{
			Identity: turnstate.Identity{Turn: turn, Account: "one", Conversation: chat.ID, Kind: "ordinary"},
			Plan:     true,
		}
		state, err := s.Execution.Begin(ctx, j)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Execution.Receive(ctx, j, state); err != nil {
			t.Fatal(err)
		}
		state.Final = "<proposed_plan>\n" + markdown + "\n</proposed_plan>"
		if err := s.Execution.Finish(ctx, j, state, "completed", ""); err != nil {
			t.Fatal(err)
		}
		return chatlog.AnswerMessageKey(turn)
	}
	older, latest := makePlan("one"), makePlan("two")
	if _, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, older, nil); !errors.Is(err, host.ErrStalePlan) {
		t.Fatalf("stale plan approval: %v", err)
	}
	if _, err := s.Conversations.ApprovePlan(ctx, "two", chat.ID, latest, nil); err == nil {
		t.Fatal("another account approved a plan")
	}
	s.QuotaConcurrentTurns = 1
	other, err := s.Conversations.Create(ctx, "one", "\u5360\u7528\u914d\u989d", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Send(ctx, "one", other.ID, "\u6392\u961f", "", "", "user"); err != nil {
		t.Fatal(err)
	}
	selection := &composer.ModelSelection{Alias: "implementation", Effort: "max"}
	if _, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, latest, selection); !errors.Is(err, host.ErrBusy) {
		t.Fatalf("quota did not stop approval: %v", err)
	}
	unchanged, err := s.Conversations.Get(ctx, "one", chat.ID)
	if err != nil || !unchanged.PlanMode || unchanged.ModelAlias != "" || unchanged.ReasoningEffort != "" {
		t.Fatalf("approval was not rolled back: %#v %v", unchanged, err)
	}
	if err := s.Conversations.Stop(ctx, "one", other.ID, false); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	ids := make(chan string, 6)
	const approvalText = "\u662f\u7684\uff0c\u5b9e\u65bd\u6b64\u8ba1\u5212"
	for range cap(ids) {
		group.Go(func() {
			id, err := s.Conversations.ApprovePlanWithDisplayText(ctx, "one", chat.ID, latest, approvalText, selection)
			if err != nil {
				t.Error(err)
			}
			ids <- id
		})
	}
	group.Wait()
	close(ids)
	turn := <-ids
	for id := range ids {
		if id != turn || id == "" {
			t.Fatalf("duplicate approval created a new turn: %q != %q", id, turn)
		}
	}
	current, err := s.DB.Run.Get(ctx, turn)
	if err != nil || current.PlanMode == nil || *current.PlanMode || current.ModelAlias != selection.Alias || current.ReasoningEffort != selection.Effort {
		t.Fatalf("approved turn: %+v, %v", current, err)
	}
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.ReplyToEQ(latest)))
	approval, err := s.DB.Message.Query().Where(message.ReplyToEQ(latest)).Only(ctx)
	if err != nil || approval.Body != approvalText || chatlog.VisibleReplyTo(approval) != "" {
		t.Fatalf("displayed approval: %+v, %v", approval, err)
	}
	if retry, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, latest, selection); err != nil || retry != turn {
		t.Fatalf("approval retry: %q, %v", retry, err)
	}
	j := agenttest.NextJob(t, s, chat.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	input, err := s.Execution.Receive(ctx, j, state)
	if err != nil || len(input) != 1 {
		t.Fatalf("execution input: %v (%d)", err, len(input))
	}
	body, ok := model.AsMessagePart[model.TextPart](input[0].Content[0])
	if !ok || !strings.HasSuffix(body.Text, chatlog.ApprovalCommand) || strings.Contains(body.Text, approvalText) || strings.Contains(body.Text, markdown) {
		t.Fatal("execution did not receive the short approval command")
	}
}

func TestBranchAtReplyWithAndWithoutCheckpoint(t *testing.T) {
	ctx := context.Background()
	s := agenttest.New(t)
	chat, err := s.Conversations.Create(ctx, "one", "\u6e90\u4f1a\u8bdd", false)
	if err != nil {
		t.Fatal(err)
	}
	send := func(text string) string {
		t.Helper()
		turn, err := s.Conversations.Send(ctx, "one", chat.ID, text, "", "", "user")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Execution.Run(ctx, turnstate.Job{
			Identity: turnstate.Identity{Turn: turn, Account: "one", Conversation: chat.ID, Kind: "ordinary"},
			Cwd:      "local:///",
		}); err != nil {
			t.Fatal(err)
		}
		return turn
	}
	first := send("\u4fdd\u7559\u8fd9\u4e00\u8f6e")
	second := send("\u6392\u9664\u540e\u7eed\u5185\u5bb9")
	if _, err := s.Conversations.Branch(ctx, "two", chat.ID, "", chatlog.AnswerMessageKey(first)); err == nil {
		t.Fatal("another account created a branch")
	}
	for _, fallback := range []bool{false, true} {
		if fallback {
			if err := s.DB.Run.UpdateOneID(first).ClearCheckpoint().Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		branch, err := s.Conversations.Branch(ctx, "one", chat.ID, "", chatlog.AnswerMessageKey(first))
		if err != nil {
			t.Fatal(err)
		}
		messages := s.DB.Message.Query().Where(message.ConversationIDEQ(branch.ID))
		agenttest.CountTest(t, 2, messages.Clone())
		sequence, err := messages.Order(message.ByID(entsql.OrderDesc())).FirstID(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if branch.BranchSourceID != chat.ID || branch.BranchSourceTitle != chat.Title || branch.BranchAfterMessageSequence != sequence {
			t.Fatalf("branch origin = %q, %q, %d, want %q, %q, %d", branch.BranchSourceID, branch.BranchSourceTitle,
				branch.BranchAfterMessageSequence, chat.ID, chat.Title, sequence)
		}
		seed := string(branch.Seed)
		if !strings.Contains(seed, "\u4fdd\u7559\u8fd9\u4e00\u8f6e") || strings.Contains(seed, "\u6392\u9664\u540e\u7eed\u5185\u5bb9") {
			t.Fatalf("invalid branch history: %s", seed)
		}
	}
	const prefix = "\u5206\u652f · "
	whole, err := s.Conversations.BranchWithTitlePrefix(ctx, "one", chat.ID, "", "", prefix)
	if err != nil {
		t.Fatal(err)
	}
	if whole.Title != prefix+chat.Title {
		t.Fatalf("branch title = %q, want %q", whole.Title, prefix+chat.Title)
	}
	lastMessage, err := s.DB.Message.Query().Where(message.IDEQ(whole.BranchAfterMessageSequence),
		message.ConversationIDEQ(whole.ID)).Select(message.FieldKey).String(ctx)
	if err != nil || lastMessage != chatlog.BranchMessageKey(whole.ID, chatlog.AnswerMessageKey(second)) {
		t.Fatalf("full branch boundary = %q, err=%v", lastMessage, err)
	}
}

func TestEmptyBranchRetainsOriginAfterSourceDeletion(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	source, err := s.Conversations.Create(ctx, "one", "\u7a7a\u4f1a\u8bdd", false)
	if err != nil {
		t.Fatal(err)
	}
	branch, err := s.Conversations.Branch(ctx, "one", source.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.Delete(ctx, "one", source.ID, false); err != nil {
		t.Fatal(err)
	}
	branch, err = s.Conversations.Get(ctx, "one", branch.ID)
	if err != nil || branch.BranchSourceID != source.ID || branch.BranchSourceTitle != source.Title || branch.BranchAfterMessageSequence != 0 {
		t.Fatalf("empty branch origin = %q, %q, %d, err=%v", branch.BranchSourceID, branch.BranchSourceTitle,
			branch.BranchAfterMessageSequence, err)
	}
}
