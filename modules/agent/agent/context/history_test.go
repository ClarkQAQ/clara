package context_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/message"
	"clara/internal/apperror"
	contexttools "clara/internal/selected/agent/agent/context"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chatlog "clara/internal/selected/chat/cloud/history"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/pkg/model"
)

func TestLargeTranscriptHasIndependentBoundedContextAndRecall(t *testing.T) {
	s := agenttest.New(t)
	ctx := context.Background()
	c, err := s.Conversations.Create(ctx, "one", "large", false)
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("\u5386\u53f2\u6b63\u6587", 4000)
	history := []model.Message{model.NewUserMessage("old question"), {Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.TextPart{Text: "old answer"}}}, model.NewUserMessage("current question")}
	raw, _ := json.Marshal(history)
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		for base := 1; base <= 10000; base += 100 {
			batch := make([]*ent.MessageCreate, 0, 100)
			for i := base; i < base+100; i++ {
				row := tx.Message.Create().SetKey(fmt.Sprintf("historic-%d", i)).SetConversationID(c.ID).SetTurnID("").
					SetRole("user").SetBody(fmt.Sprintf("visible message %d", i)).SetCreatedAt(int64(i))
				if i == 9 || i == 11 {
					row.SetChannelID("other-channel")
				}
				batch = append(batch, row)
			}
			if err := tx.Message.CreateBulk(batch...).Exec(ctx); err != nil {
				return err
			}
		}
		if err := tx.Message.Create().SetKey("long").SetConversationID(c.ID).SetTurnID("").SetRole("assistant").
			SetBody(long).SetCreatedAt(10001).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Event.Create().SetConversationID(c.ID).SetTurnID("").SetKind("reasoning.text").
			SetBody("secret tool thought").SetCreatedAt(1).Exec(ctx); err != nil {
			return err
		}
		return tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(c.ID)).SetHistory(raw).Exec(ctx)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Context.Fold(ctx, "one", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Context.Compress(ctx, "one", c.ID); err != nil {
		t.Fatal(err)
	}
	if detail, _ := apperror.Details(s.Context.Fold(ctx, "one", c.ID)); detail.Reason != "context_fold_empty" {
		t.Fatalf("compacted history should have no further exchanges to fold: %+v", detail)
	}
	page, err := s.Search.Recall(ctx, "one", c.ID, chatsearch.MessageSearch{Query: "visible message 1", Limit: 30})
	if err != nil || len(page.Messages) != 30 || !page.HasMore {
		t.Fatalf("recall %d %v", len(page.Messages), err)
	}
	hidden, err := s.Search.Recall(ctx, "one", c.ID, chatsearch.MessageSearch{Query: "secret tool thought", Scope: "all"})
	if err != nil || len(hidden.Messages) != 0 {
		t.Fatalf("hidden data leaked: %+v %v", hidden, err)
	}
	foreign, err := s.Search.Recall(ctx, "two", c.ID, chatsearch.MessageSearch{Scope: "all"})
	if err != nil || len(foreign.Messages) != 0 {
		t.Fatalf("account data leaked: %+v %v", foreign, err)
	}
	center, err := s.Search.Recall(ctx, "one", c.ID, chatsearch.MessageSearch{Message: "historic-10", Channel: "web"})
	if err != nil || len(center.Messages) != 1 {
		t.Fatalf("anchor: %+v %v", center, err)
	}
	sequence := center.Messages[0].Sequence
	for _, check := range []struct {
		search chatsearch.MessageSearch
		want   []string
	}{
		{chatsearch.MessageSearch{Before: sequence, Limit: 2}, []string{"historic-9", "historic-8"}},
		{chatsearch.MessageSearch{After: sequence, Limit: 2}, []string{"historic-11", "historic-12"}},
		{chatsearch.MessageSearch{Scope: "all", Before: sequence, Limit: 2}, []string{"historic-9", "historic-8"}},
		{chatsearch.MessageSearch{Scope: "all", After: sequence, Limit: 2}, []string{"historic-11", "historic-12"}},
		{chatsearch.MessageSearch{Channel: "web", Before: sequence, Limit: 2}, []string{"historic-8", "historic-7"}},
		{chatsearch.MessageSearch{Channel: "web", After: sequence, Limit: 2}, []string{"historic-12", "historic-13"}},
		{chatsearch.MessageSearch{Around: sequence, Limit: 3}, []string{"historic-9", "historic-10", "historic-11"}},
	} {
		got, err := s.Search.Recall(ctx, "one", c.ID, check.search)
		if err != nil || len(got.Messages) != len(check.want) || !got.HasMore {
			t.Fatalf("page %+v: %+v %v", check.search, got, err)
		}
		for index, want := range check.want {
			if got.Messages[index].ID != want {
				t.Fatalf("page %+v row %d: got %s, want %s", check.search, index, got.Messages[index].ID, want)
			}
		}
	}
	foreign, err = s.Search.Recall(ctx, "two", "", chatsearch.MessageSearch{Scope: "all", Message: "historic-10"})
	if err != nil || len(foreign.Messages) != 0 {
		t.Fatalf("foreign message ID leaked: %+v %v", foreign, err)
	}
	var restored strings.Builder
	offset := 0
	for {
		page, err := s.Search.Recall(ctx, "one", c.ID, chatsearch.MessageSearch{Message: "long", Offset: offset})
		if err != nil || len(page.Messages) != 1 {
			t.Fatalf("segment: %+v %v", page, err)
		}
		restored.WriteString(page.Messages[0].Text)
		offset = page.Messages[0].NextOffset
		if offset == 0 {
			break
		}
	}
	if restored.String() != long {
		t.Fatal("long message was irreversibly truncated")
	}
	branch, err := s.Conversations.Branch(ctx, "one", c.ID, "full copy", "")
	if err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 10001, s.DB.Message.Query().Where(message.ConversationIDEQ(branch.ID)))
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.ConversationIDEQ(branch.ID),
		message.IDEQ(branch.BranchAfterMessageSequence), message.KeyEQ(chatlog.BranchMessageKey(branch.ID, "long"))))
	agenttest.SubmitTest(t, s, c.ID, "next", "steer")
	state, err := s.Execution.Begin(ctx, agenttest.NextJob(t, s, c.ID))
	if err != nil || len(state.History) > 3 {
		t.Fatalf("loaded transcript as context: %+v %v", state, err)
	}
	agenttest.CountTest(t, 10002, s.DB.Message.Query().Where(message.ConversationIDEQ(c.ID)))
}

func TestContextRewritePreservesCurrentToolsAndNewInput(t *testing.T) {
	history := []model.Message{model.NewUserMessage("old"), model.NewUserMessage("current")}
	editor := &contexttools.Editor{}
	editor.Prepare(history)
	tools := editor.Tools(demo.Fixture{})
	if _, err := tools[1].Run(context.Background(), model.ToolCall{ID: "fold", Input: "{}"}); err != nil {
		t.Fatal(err)
	}
	history = append(history, model.Message{Role: model.MessageRoleAssistant, Content: []model.MessagePart{model.ToolCallPart{ToolCallID: "fold", ToolName: "clara__context__fold", Input: "{}"}}}, model.Message{Role: model.MessageRoleTool, Content: []model.MessagePart{model.ToolResultPart{ToolCallID: "fold", Output: model.ToolResultOutputContentText{Text: "done"}}}}, model.NewUserMessage("new steering"))
	rewritten, changed := editor.Prepare(history)
	if !changed || len(rewritten) != 5 {
		t.Fatalf("rewrite dropped tail: %+v", rewritten)
	}
	if text, _ := model.AsMessagePart[model.TextPart](rewritten[4].Content[0]); text.Text != "new steering" {
		t.Fatal("steering lost")
	}
}
