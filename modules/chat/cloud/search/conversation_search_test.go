package search_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"clara/ent/cloud/conversation"
	"clara/ent/cloud/submission"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/chat/cloud/activity"
	"clara/internal/selected/chat/cloud/host"
	chatsearch "clara/internal/selected/chat/cloud/search"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/testutil"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/plan"
)

func TestSearchConversations(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			store := agenttest.OpenAgentFeatureTestStore(t, backend)
			for _, account := range []string{"one", "two"} {
				if err := testutil.Account(ctx, store, account, account+"@test.local"); err != nil {
					t.Fatal(err)
				}
			}
			const term = "100%_Go!"
			for _, chat := range []struct {
				id, title, account string
				updated            int64
			}{
				{"exact", "100%_GO!", "one", 1},
				{"prefix", term + " today", "one", 2},
				{"contains-b", "Learn " + term, "one", 3},
				{"contains-a", "Learn " + term, "one", 3},
				{"file", "Documents", "one", 5},
				{"body", "Notes", "one", 4},
				{"wildcard", "100XXGo!", "one", 9},
				{"temp", term, "one", 9},
				{"foreign", term, "two", 9},
			} {
				if err := store.Conversation.Create().SetID(chat.id).SetAccountID(chat.account).SetTitle(chat.title).
					SetKind(conversation.KindOrdinary).SetTemporary(chat.id == "temp").SetArchived(chat.id == "prefix").
					SetUpdatedAt(chat.updated).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			write := func(chat, key, body string) {
				t.Helper()
				row := store.Message.Create().SetKey(key).SetConversationID(chat).SetTurnID("").SetRole("user").SetBody(body).SetCreatedAt(1)
				if chat == "file" {
					row.SetAttachment([]byte(`{"name":"100%_go!.txt"}`))
				}
				if err := row.Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			write("temp", "temp", term)
			write("foreign", "foreign", term)
			write("wildcard", "wildcard", "100XXGo!")
			write("file", "attachment", "")
			write("body", "text", "About "+term)
			for i := range 201 {
				write("prefix", fmt.Sprintf("repeat-%d", i), term)
			}
			write("prefix", "unrelated", "Something else")

			s := agent.New(store, nil, nil, nil, 0, nil)
			first, cursor, err := s.Search.Conversations(ctx, "one", "", chatsearch.ConversationSearch{Query: " " + term + " ", Limit: 3})
			if err != nil || len(first) != 3 || cursor == "" {
				t.Fatalf("first page: %+v, %q, %v", first, cursor, err)
			}
			if first[0].Sequence != 0 || first[0].Title != "100%_GO!" || first[1].ID != "repeat-200" {
				t.Fatalf("title-only and latest matching message: %+v", first)
			}
			second, next, err := s.Search.Conversations(ctx, "one", "", chatsearch.ConversationSearch{Query: term, Cursor: cursor, Limit: 20})
			if err != nil || len(second) != 3 || next != "" {
				t.Fatalf("second page: %+v, %q, %v", second, next, err)
			}
			var ids []string
			for _, hit := range slices.Concat(first, second) {
				ids = append(ids, hit.ConversationID)
			}
			if !slices.Equal(ids, []string{"exact", "prefix", "contains-b", "contains-a", "file", "body"}) {
				t.Fatalf("conversation order across pages: %v", ids)
			}
			if second[1].Attachment == nil || second[1].Attachment.Name != "100%_go!.txt" || second[2].Body != "About "+term {
				t.Fatalf("file and text matches: %+v", second)
			}
			for _, request := range []struct{ account, term, cursor string }{
				{"two", term, cursor}, {"one", "unrelated", cursor}, {"one", term, "!"}, {"one", " ", ""},
			} {
				if _, _, err := s.Search.Conversations(ctx, request.account, "", chatsearch.ConversationSearch{Query: request.term, Cursor: request.cursor, Limit: 3}); !errors.Is(err, host.ErrInvalid) {
					t.Fatalf("accepted invalid query or cursor: %v", err)
				}
			}
			matches, nextPage, err := s.Search.Messages(ctx, "one", chatsearch.ConversationSearch{Query: term})
			if err != nil || nextPage == "" || len(matches) != 50 || matches[0].ID != "repeat-200" || matches[49].ID != "repeat-151" {
				t.Fatalf("ungrouped message search: %d matches, %v", len(matches), err)
			}

			search := s.SessionTools.Tools(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: "exact"}})[0]
			recent := runConversationSearch(t, search, chatsearch.ConversationSearch{Limit: 2})
			if len(recent.Conversations) != 2 || recent.Conversations[0].ID != "wildcard" || recent.Conversations[1].ID != "file" || recent.NextCursor == "" {
				t.Fatalf("recent conversations: %+v", recent)
			}
			older := runConversationSearch(t, search, chatsearch.ConversationSearch{Cursor: recent.NextCursor})
			if len(older.Conversations) != 4 || older.Conversations[0].ID != "body" || older.Conversations[3].ID != "prefix" || older.NextCursor != "" {
				t.Fatalf("older conversations: %+v", older)
			}
			found := runConversationSearch(t, search, chatsearch.ConversationSearch{Query: term, Limit: 1})
			if len(found.Conversations) != 1 || found.Conversations[0].ID != "prefix" || found.NextCursor == "" {
				t.Fatalf("title match excluding current chat: %+v", found)
			}
			more := runConversationSearch(t, search, chatsearch.ConversationSearch{Query: term, Cursor: found.NextCursor})
			if len(more.Conversations) != 4 || more.Conversations[2].ID != "file" || more.Conversations[3].ID != "body" || more.NextCursor != "" {
				t.Fatalf("message and attachment matches: %+v", more)
			}
			if err := store.Submission.Create().SetConversationID("file").SetKey("attachment").SetBody("").
				SetMode(submission.ModeSteer).SetStatus(submission.StatusSteering).SetCreatedAt(1).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if pending := runConversationSearch(t, search, chatsearch.ConversationSearch{Query: ".txt"}); len(pending.Conversations) != 0 {
				t.Fatalf("undelivered attachment matched: %+v", pending)
			}
			if err := store.Submission.Update().Where(submission.KeyEQ("attachment")).SetStatus(submission.StatusDelivered).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if sent := runConversationSearch(t, search, chatsearch.ConversationSearch{Query: ".txt"}); len(sent.Conversations) != 1 || sent.Conversations[0].ID != "file" {
				t.Fatalf("delivered attachment missing: %+v", sent)
			}
			for _, current := range []string{"temp", "foreign", "missing"} {
				if page := runConversationSearch(t, s.SessionTools.Tools(turnstate.Job{Identity: turnstate.Identity{Account: "one", Conversation: current}})[0], chatsearch.ConversationSearch{}); len(page.Conversations) != 0 {
					t.Fatalf("results from isolated or unavailable conversation %q: %+v", current, page)
				}
			}
		})
	}
}

func runConversationSearch(t *testing.T, search tool.Tool, in chatsearch.ConversationSearch) chatsearch.ConversationSearchPage {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	result, err := search.Run(t.Context(), model.ToolCall{Input: string(raw)})
	if err != nil || result.IsError {
		t.Fatalf("clara__session__list(%s): %s, %v", raw, result.Content, err)
	}
	var page chatsearch.ConversationSearchPage
	decoder := json.NewDecoder(strings.NewReader(result.Content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&page); err != nil || page.Conversations == nil {
		t.Fatalf("expected conversation metadata: %s, %v", result.Content, err)
	}
	return page
}

func TestConversationSearchToolAccess(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	ordinary := agenttest.OrdinaryTest(t, s)
	personal, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.Conversations.Create(ctx, "one", "Case notes", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Message.Create().SetConversationID(target.ID).SetKey("case-message").SetBody("Review the draft").
		SetCreatedAt(1).SetTurnID("").SetRole("assistant").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, j := range []turnstate.Job{
		{Identity: turnstate.Identity{Account: "one", Kind: "ordinary", Conversation: ordinary.ID}},
		{Identity: turnstate.Identity{Account: "one", Kind: "ordinary", Conversation: ordinary.ID}, Plan: true},
		{Identity: turnstate.Identity{Account: "one", Kind: "clara", Conversation: personal.ID}},
		{Identity: turnstate.Identity{Account: "one", Kind: "ordinary"}, Temporary: true},
	} {
		items, _ := s.Tools.Assemble(j)
		tools := make(map[string]tool.Tool)
		for _, item := range items {
			tools[item.Info().Name] = item
		}
		search := tools["clara__session__list"]
		if tools["clara__context__list"] == nil || (search == nil) != j.Temporary {
			t.Fatalf("wrong search tools for %s (plan=%t, temporary=%t)", j.Kind, j.Plan, j.Temporary)
		}
		if j.Temporary {
			continue
		}
		if info := search.Info(); info.Effect != tool.EffectRead || !info.Parallel || plan.Exploration(ctx, info, model.ToolCall{}) != nil {
			t.Fatalf("clara__session__list is not a parallel read tool: %+v", info)
		}
		page := runConversationSearch(t, search, chatsearch.ConversationSearch{Query: "case"})
		if len(page.Conversations) != 1 || page.Conversations[0].ID != target.ID || page.Conversations[0].Title != target.Title ||
			page.Conversations[0].UpdatedAt != target.UpdatedAt {
			t.Fatalf("target metadata: %+v", page)
		}
		input := fmt.Sprintf(`{"owner_id":%q}`, page.Conversations[0].ID)
		out, err := tools["clara__context__list"].Run(ctx, model.ToolCall{Input: input})
		var result chatsearch.SearchPage
		if err != nil || out.IsError || json.Unmarshal([]byte(out.Content), &result) != nil || len(result.Messages) != 1 ||
			result.Messages[0].Owner != target.ID || result.Messages[0].Text != "Review the draft" {
			t.Fatalf("clara__context__list(%s): %s, %v", input, out.Content, err)
		}
	}
}

func TestConversationSearchActivity(t *testing.T) {
	s := agenttest.New(t)
	ctx := t.Context()
	chat := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, chat.ID, "Find notes", "steer")
	j := agenttest.NextJob(t, s, chat.ID)
	if _, err := s.Execution.Begin(ctx, j); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, input, category, label string }{
		{"clara__session__list", `{"query":"  Case notes  ","cursor":"page"}`, "search", "Case notes"},
		{"read", `{"ref":"output-23"}`, "read", "output-23"},
	} {
		call := model.ToolCallContent{ToolName: test.name, Input: test.input}
		id, err := s.Activity.RecordToolCall(ctx, j, call)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := s.DB.Event.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		var activity activity.ToolActivity
		if err := json.Unmarshal([]byte(saved.Body), &activity); err != nil || activity.Category != test.category || activity.Label != test.label {
			t.Fatalf("%s activity: %s, %v", test.name, saved.Body, err)
		}
	}
}
