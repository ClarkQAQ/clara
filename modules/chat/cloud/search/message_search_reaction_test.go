package search_test

import (
	"encoding/json"
	"maps"
	"strconv"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	chatlog "clara/internal/selected/chat/cloud/history"
	chatsearch "clara/internal/selected/chat/cloud/search"
	"clara/pkg/model"
)

func TestMessageSearchReturnsCurrentReactionsOnClaraWebReply(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	clara, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	input := agenttest.SubmitTest(t, s, clara.ID, "question", "steer")
	run := agenttest.NextJob(t, s, clara.ID)
	if _, err := s.Execution.Begin(ctx, run); err != nil {
		t.Fatal(err)
	}
	const replyText = "historical reply with reactions"
	reply, err := s.Messages.SendOutput(ctx, "one", clara.ID, run.Turn, "reply", chatlog.SendOutput{Channel: "web", Text: replyText})
	if err != nil {
		t.Fatal(err)
	}

	type searchHit struct {
		ID        string          `json:"id"`
		Sequence  int64           `json:"sequence"`
		Role      string          `json:"role"`
		Channel   string          `json:"channel"`
		Text      string          `json:"text"`
		Reactions json.RawMessage `json:"reactions"`
	}
	search := func(account, conversation string, in chatsearch.MessageSearch) []searchHit {
		t.Helper()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		result, err := s.ContextTools.List(account, conversation).Run(ctx, model.ToolCall{Input: string(raw)})
		if err != nil || result.IsError {
			t.Fatalf("search %+v failed: %s, %v", in, result.Content, err)
		}
		var page struct {
			Messages []searchHit `json:"messages"`
		}
		if err := json.Unmarshal([]byte(result.Content), &page); err != nil {
			t.Fatal(err)
		}
		return page.Messages
	}
	findReply := func(conversation string, in chatsearch.MessageSearch) searchHit {
		t.Helper()
		hits := search("one", conversation, in)
		if len(hits) != 1 || hits[0].ID != "#"+strconv.FormatInt(hits[0].Sequence, 10) || hits[0].Role != "assistant" || hits[0].Channel != "web" || hits[0].Text != replyText {
			t.Fatalf("search %+v returned unexpected reply: %+v", in, hits)
		}
		return hits[0]
	}
	assertReactions := func(hit searchHit, want map[string]string) {
		t.Helper()
		if len(want) == 0 {
			if len(hit.Reactions) != 0 {
				t.Fatalf("expected no reactions field on %s, got %s", hit.ID, hit.Reactions)
			}
			return
		}
		var got map[string]string
		if err := json.Unmarshal(hit.Reactions, &got); err != nil || !maps.Equal(got, want) {
			t.Fatalf("reactions on %s = %s, want %v: %v", hit.ID, hit.Reactions, want, err)
		}
	}
	setUser := func(value string) {
		t.Helper()
		if _, err := s.Messages.React(ctx, "one", clara.ID, reply.ID, value); err != nil {
			t.Fatal(err)
		}
	}
	setClara := func(call, value string) {
		t.Helper()
		raw, err := json.Marshal(map[string]string{"message_id": reply.ID, "emoji": value})
		if err != nil {
			t.Fatal(err)
		}
		result, err := s.Messages.ReactionTool(run).Run(ctx, model.ToolCall{ID: call, Input: string(raw)})
		if err != nil || result.IsError {
			t.Fatalf("set Clara reaction %q: %s, %v", value, result.Content, err)
		}
	}

	byID := chatsearch.MessageSearch{Message: reply.ID}
	original := findReply(clara.ID, byID)
	byID.Message = original.ID
	assertReactions(original, nil)
	setUser("👍")
	setClara("react", "😂")
	both := map[string]string{"user_emoji": "👍", "clara_emoji": "😂"}
	assertReactions(findReply(clara.ID, byID), both)
	assertReactions(findReply(clara.ID, chatsearch.MessageSearch{Query: "historical reply"}), both)
	assertReactions(findReply(clara.ID, chatsearch.MessageSearch{Around: original.Sequence, Limit: 1}), both)
	unreacted := search("one", clara.ID, chatsearch.MessageSearch{Message: input.MessageID})
	if len(unreacted) != 1 || unreacted[0].ID != "#"+strconv.FormatInt(unreacted[0].Sequence, 10) {
		t.Fatalf("expected unreacted user message, got %+v", unreacted)
	}
	assertReactions(unreacted[0], nil)

	ordinary := agenttest.OrdinaryTest(t, s)
	allByID := chatsearch.MessageSearch{Scope: "all", Message: original.ID}
	assertReactions(findReply(ordinary.ID, allByID), both)
	foreign, err := s.Conversations.Ensure(ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	if hits := search("two", foreign.ID, allByID); len(hits) != 0 {
		t.Fatalf("foreign message or reactions leaked: %+v", hits)
	}

	setUser("👎")
	setClara("replace", "👏")
	assertReactions(findReply(clara.ID, byID), map[string]string{"user_emoji": "👎", "clara_emoji": "👏"})
	setUser("")
	assertReactions(findReply(clara.ID, byID), map[string]string{"clara_emoji": "👏"})
	setClara("clear", "")
	assertReactions(findReply(clara.ID, byID), nil)
}
