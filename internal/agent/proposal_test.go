package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"clara-cloud/ent/message"
	"clara-code/pkg/model"
	entsql "entgo.io/ent/dialect/sql"
)

func TestParseProposal(t *testing.T) {
	const block = "<proposed_plan>\n# 实施\n</proposed_plan>"
	proposal, ok := ParseProposal("前言\n\n" + block + "\n\n后记")
	if !ok || proposal != (Proposal{Before: "前言", Markdown: "# 实施", After: "后记"}) {
		t.Fatalf("unexpected proposal: %#v (%t)", proposal, ok)
	}
	for _, text := range []string{
		"```md\n" + block + "\n```",
		"~~~md\n" + block + "\n~~~",
		"    <proposed_plan>\n# 实施\n    </proposed_plan>",
		"<proposed_plan>\n# 实施",
		block + "\n" + block,
		"<proposed_plan>\n\n</proposed_plan>",
	} {
		if _, ok := ParseProposal(text); ok {
			t.Errorf("accepted incomplete or quoted proposal %q", text)
		}
	}
}

func TestApprovePlanTransaction(t *testing.T) {
	ctx := context.Background()
	s := testService(t)
	chat, err := s.Create(ctx, "one", "计划", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	const tail = "完整计划的最后一行"
	markdown := "# 完整计划\n" + strings.Repeat("步骤\n", 1000) + tail
	makePlan := func(request string) string {
		t.Helper()
		turn, err := s.Send(ctx, "one", chat.ID, "制定计划", "", request, "user")
		if err != nil {
			t.Fatal(err)
		}
		j := job{turn: turn, account: "one", conversation: chat.ID, kind: "ordinary", plan: true}
		state, err := s.begin(ctx, j)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.receive(ctx, j, state); err != nil {
			t.Fatal(err)
		}
		state.Final = "<proposed_plan>\n" + markdown + "\n</proposed_plan>"
		if err := s.finish(ctx, j, state, "completed", ""); err != nil {
			t.Fatal(err)
		}
		return turn + ":answer"
	}
	older, latest := makePlan("one"), makePlan("two")
	if _, err := s.ApprovePlan(ctx, "one", chat.ID, older, nil); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("stale plan approval: %v", err)
	}
	if _, err := s.ApprovePlan(ctx, "two", chat.ID, latest, nil); err == nil {
		t.Fatal("another account approved a plan")
	}
	s.QuotaConcurrentTurns = 1
	other, err := s.Create(ctx, "one", "占用配额", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(ctx, "one", other.ID, "排队", "", "", "user"); err != nil {
		t.Fatal(err)
	}
	selection := &ModelSelection{Alias: "implementation", Effort: "max"}
	if _, err := s.ApprovePlan(ctx, "one", chat.ID, latest, selection); !errors.Is(err, ErrBusy) {
		t.Fatalf("quota did not stop approval: %v", err)
	}
	unchanged, err := s.Get(ctx, "one", chat.ID)
	if err != nil || !unchanged.PlanMode || unchanged.ModelAlias != "" || unchanged.ReasoningEffort != "" {
		t.Fatalf("approval was not rolled back: %#v %v", unchanged, err)
	}
	if err := s.Stop(ctx, "one", other.ID, false); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	ids := make(chan string, 6)
	for range cap(ids) {
		group.Go(func() {
			id, err := s.ApprovePlan(ctx, "one", chat.ID, latest, selection)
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
	countTest(t, 1, s.DB.Message.Query().Where(message.ReplyToEQ(latest)))
	j := job{turn: turn, account: "one", conversation: chat.ID, kind: "ordinary"}
	state, err := s.begin(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	input, err := s.receive(ctx, j, state)
	if err != nil || len(input) != 1 {
		t.Fatalf("execution input: %v (%d)", err, len(input))
	}
	body, ok := model.AsMessagePart[model.TextPart](input[0].Content[0])
	if !ok || !strings.Contains(body.Text, markdown) {
		t.Fatal("execution did not receive the complete approved plan")
	}
}

func TestBranchAtReplyWithAndWithoutCheckpoint(t *testing.T) {
	ctx := context.Background()
	s := testService(t)
	chat, err := s.Create(ctx, "one", "源会话", false)
	if err != nil {
		t.Fatal(err)
	}
	send := func(text string) string {
		t.Helper()
		turn, err := s.Send(ctx, "one", chat.ID, text, "", "", "user")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.run(ctx, job{turn: turn, account: "one", conversation: chat.ID, kind: "ordinary", cwd: "local:///"}); err != nil {
			t.Fatal(err)
		}
		return turn
	}
	first := send("保留这一轮")
	second := send("排除后续内容")
	if _, err := s.Branch(ctx, "two", chat.ID, "", first+":answer"); err == nil {
		t.Fatal("another account created a branch")
	}
	for _, fallback := range []bool{false, true} {
		if fallback {
			if err := s.DB.Run.UpdateOneID(first).ClearCheckpoint().Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		branch, err := s.Branch(ctx, "one", chat.ID, "", first+":answer")
		if err != nil {
			t.Fatal(err)
		}
		messages := s.DB.Message.Query().Where(message.ConversationIDEQ(branch.ID))
		countTest(t, 2, messages.Clone())
		sequence, err := messages.Order(message.ByID(entsql.OrderDesc())).FirstID(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if branch.BranchSourceID != chat.ID || branch.BranchSourceTitle != chat.Title || branch.BranchAfterMessageSequence != sequence {
			t.Fatalf("branch origin = %q, %q, %d, want %q, %q, %d", branch.BranchSourceID, branch.BranchSourceTitle,
				branch.BranchAfterMessageSequence, chat.ID, chat.Title, sequence)
		}
		seed := string(branch.Seed)
		if !strings.Contains(seed, "保留这一轮") || strings.Contains(seed, "排除后续内容") {
			t.Fatalf("invalid branch history: %s", seed)
		}
	}
	whole, err := s.Branch(ctx, "one", chat.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	lastMessage, err := s.DB.Message.Query().Where(message.IDEQ(whole.BranchAfterMessageSequence),
		message.ConversationIDEQ(whole.ID)).Select(message.FieldKey).String(ctx)
	if err != nil || lastMessage != whole.ID+":"+second+":answer" {
		t.Fatalf("full branch boundary = %q, err=%v", lastMessage, err)
	}
}

func TestEmptyBranchRetainsOriginAfterSourceDeletion(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	source, err := s.Create(ctx, "one", "空会话", false)
	if err != nil {
		t.Fatal(err)
	}
	branch, err := s.Branch(ctx, "one", source.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "one", source.ID, false); err != nil {
		t.Fatal(err)
	}
	branch, err = s.Get(ctx, "one", branch.ID)
	if err != nil || branch.BranchSourceID != source.ID || branch.BranchSourceTitle != source.Title || branch.BranchAfterMessageSequence != 0 {
		t.Fatalf("empty branch origin = %q, %q, %d, err=%v", branch.BranchSourceID, branch.BranchSourceTitle,
			branch.BranchAfterMessageSequence, err)
	}
}
