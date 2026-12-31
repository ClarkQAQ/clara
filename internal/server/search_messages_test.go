package server

import (
	"strconv"
	"testing"

	v1 "clara/internal/rpc/cloud/v1"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	"connectrpc.com/connect"
)

func TestSearchMessagesGroupedRPC(t *testing.T) {
	ctx := t.Context()
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, demo.Fixture{}, 1, app.Log).Services
	title, err := app.Agents.Conversations.Create(ctx, "one", "Manual", false)
	if err != nil {
		t.Fatal(err)
	}
	body, err := app.Agents.Conversations.Create(ctx, "one", "Notes", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Auth.DB.Message.Create().SetConversationID(body.ID).SetKey("notes").SetTurnID("").
		SetRole("assistant").SetBody("See the manual").SetCreatedAt(123).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	req := &v1.SearchMessagesRequest{Term: "manual", GroupByConversation: true, Limit: 1}
	first, err := app.endpoints().SearchMessages(ctx, wikiRequest(fixture, "one", req))
	if err != nil || len(first.Msg.Hits) != 1 || first.Msg.NextCursor == "" || first.Msg.Hits[0].ConversationId != title.ID ||
		first.Msg.Hits[0].Title != "Manual" || first.Msg.Hits[0].Message != nil {
		t.Fatalf("title-only hit: %v, %v", first, err)
	}
	req.Cursor = first.Msg.NextCursor
	second, err := app.endpoints().SearchMessages(ctx, wikiRequest(fixture, "one", req))
	if err != nil || len(second.Msg.Hits) != 1 || second.Msg.NextCursor != "" || second.Msg.Hits[0].ConversationId != body.ID ||
		second.Msg.Hits[0].Message.GetText() != "See the manual" {
		t.Fatalf("message hit: %v, %v", second, err)
	}
	req.Term = "notes"
	if _, err := app.endpoints().SearchMessages(ctx, wikiRequest(fixture, "one", req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("cursor accepted for different term: %v", err)
	}
	req.Term, req.ExcludeConversationId = "manual", title.ID
	if _, err := app.endpoints().SearchMessages(ctx, wikiRequest(fixture, "one", req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("cursor accepted for different excluded conversation: %v", err)
	}
	req.Cursor = ""
	excluded, err := app.endpoints().SearchMessages(ctx, wikiRequest(fixture, "one", req))
	if err != nil || len(excluded.Msg.Hits) != 1 || excluded.Msg.Hits[0].ConversationId != body.ID || excluded.Msg.NextCursor != "" {
		t.Fatalf("expected a full page after excluding the title hit: %v, %v", excluded, err)
	}
}

func TestSearchMessagesUngroupedRPC(t *testing.T) {
	ctx := t.Context()
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, demo.Fixture{}, 1, app.Log).Services
	for i, count := range []int{1, 201} {
		chat, err := app.Agents.Conversations.Create(ctx, "one", "Notes", false)
		if err != nil {
			t.Fatal(err)
		}
		for j := range count {
			if err := app.Auth.DB.Message.Create().SetConversationID(chat.ID).SetKey("hit-" + strconv.Itoa(i+j)).SetTurnID("").
				SetRole("user").SetBody("needle").SetCreatedAt(123).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	req := &v1.SearchMessagesRequest{Term: "needle"}
	seen := 0
	for {
		page, err := app.endpoints().SearchMessages(ctx, wikiRequest(fixture, "one", req))
		if err != nil {
			t.Fatal(err)
		}
		want := 17
		if seen == 0 {
			want = 50
		}
		if got := len(page.Msg.Hits); got != min(want, 202-seen) || got == 0 {
			t.Fatalf("at %d: %d hits", seen, got)
		}
		for _, hit := range page.Msg.Hits {
			if got := hit.Message.GetId(); got != "hit-"+strconv.Itoa(201-seen) {
				t.Fatalf("at %d: %s", seen, got)
			}
			seen++
		}
		if page.Msg.NextCursor == "" {
			break
		}
		req.Cursor = page.Msg.NextCursor
		if req.Limit == 0 {
			req.Limit = 17
			req.Term = "other"
			if _, err := app.endpoints().SearchMessages(ctx, wikiRequest(fixture, "one", req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("cursor accepted for different term: %v", err)
			}
			req.Term = "needle"
		}
	}
	if seen != 202 {
		t.Fatalf("got %d hits", seen)
	}
}
