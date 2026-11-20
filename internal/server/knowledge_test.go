package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"clara-cloud/ent/run"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/knowledge"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"connectrpc.com/connect"
)

func TestKnowledgeRPCSharingAndLiveRevocation(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Knowledge = knowledge.New(fixture.app.Auth.DB, fixture.app.Blobs)
	host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
	defer host.Close()
	client := clarav1connect.NewKnowledgeSpacesServiceClient(host.Client(), host.URL+"/api/rpc")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	newSpace, err := client.CreateSpace(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgeSpaceRequest{Name: "团队手册"}))
	if err != nil {
		t.Fatal(err)
	}
	spaceID := newSpace.Msg.Id
	created, err := client.CreatePage(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgePageRequest{
		SpaceId: spaceID, Title: "部署手册", Markdown: "发布说明",
	}))
	if err != nil {
		t.Fatal(err)
	}
	pageID := created.Msg.Id
	page := &v1.KnowledgePageKey{SpaceId: spaceID, PageId: pageID}
	if _, err := client.GetPage(ctx, wikiRequest(fixture, "two", page)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("unshared page returned %v", err)
	}
	invite, err := client.InviteMember(ctx, wikiRequest(fixture, "one", &v1.InviteKnowledgeMemberRequest{
		SpaceId: spaceID, Email: "two@library.test", Role: "editor",
	}))
	if err != nil || !invite.Msg.Invited {
		t.Fatalf("invitation: %+v, %v", invite, err)
	}
	pending, err := client.ListInvitations(ctx, wikiRequest(fixture, "two", &v1.ListKnowledgeSpacesRequest{}))
	if err != nil || len(pending.Msg.Invitations) != 1 || pending.Msg.Invitations[0].GetSpace().GetShared() {
		t.Fatalf("pending invitations: %+v, %v", pending, err)
	}
	if _, err := client.RespondToInvite(ctx, wikiRequest(fixture, "two", &v1.RespondToKnowledgeInviteRequest{SpaceId: spaceID, Accept: true})); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"one", "two"} {
		list, err := client.ListSpaces(ctx, wikiRequest(fixture, actor, &v1.ListKnowledgeSpacesRequest{}))
		if err != nil || len(list.Msg.Spaces) != 1 || !list.Msg.Spaces[0].Shared {
			t.Fatalf("%s shared space: %+v, %v", actor, list, err)
		}
	}
	const tabTwo = "two:session-tab-two"
	stream, err := client.WatchPage(ctx, wikiRequest(fixture, "two", &v1.WatchKnowledgePageRequest{
		SpaceId: spaceID, PageId: pageID, ClientId: tabTwo, AfterRevision: created.Msg.Revision,
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() || stream.Msg().GetPresence() == nil {
		t.Fatalf("initial stream presence: %v", stream.Err())
	}
	steps := &v1.ApplyKnowledgePageStepsRequest{
		SpaceId: spaceID, PageId: pageID, BaseRevision: created.Msg.Revision, ClientId: tabTwo, OperationId: "operation-one",
		StepsJson: []string{`{"stepType":"replace","from":5,"to":5,"slice":{"content":[{"type":"text","text":"与回滚"}]}}`},
	}
	if _, err := client.ApplyPageSteps(ctx, wikiRequest(fixture, "one", steps)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("spoofed tab ID returned %v", err)
	}
	steps.ClientId = "one:session-tab-one"
	applied, err := client.ApplyPageSteps(ctx, wikiRequest(fixture, "one", steps))
	if err != nil || applied.Msg.Page.Markdown != "发布说明与回滚" {
		t.Fatalf("apply: %+v, %v", applied, err)
	}
	if !stream.Receive() || stream.Msg().GetBatch().GetToRevision() != applied.Msg.Page.Revision {
		t.Fatalf("viewer did not receive committed edit: %+v, %v", stream.Msg(), stream.Err())
	}
	search, err := client.SearchPages(ctx, wikiRequest(fixture, "two", &v1.SearchKnowledgePagesRequest{Query: "回滚"}))
	if err != nil || len(search.Msg.Hits) != 1 || search.Msg.Hits[0].Page.Id != pageID {
		t.Fatalf("search: %+v, %v", search, err)
	}
	base := "/api/knowledge/spaces/" + spaceID + "/pages/" + pageID + "/attachments"
	raw := fixture.request(t, "two", http.MethodPost, base+"?name=file.txt", []byte("team attachment"), http.StatusCreated)
	var file struct{ ID string }
	if err := json.Unmarshal(raw.Body.Bytes(), &file); err != nil || file.ID == "" {
		t.Fatalf("upload: %s, %v", raw.Body.String(), err)
	}
	attachmentPath := base + "/" + file.ID
	fixture.request(t, "", http.MethodGet, attachmentPath, nil, http.StatusUnauthorized)
	got := fixture.request(t, "one", http.MethodGet, attachmentPath, nil, http.StatusOK)
	if got.Body.String() != "team attachment" || !strings.Contains(got.Header().Get("Content-Disposition"), "attachment;") || got.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("download: %+v, %q", got.Header(), got.Body.String())
	}
	if _, err := client.RemoveMember(ctx, wikiRequest(fixture, "one", &v1.KnowledgeMemberKey{SpaceId: spaceID, AccountId: "two"})); err != nil {
		t.Fatal(err)
	}
	list, err := client.ListSpaces(ctx, wikiRequest(fixture, "one", &v1.ListKnowledgeSpacesRequest{}))
	if err != nil || len(list.Msg.Spaces) != 1 || list.Msg.Spaces[0].Shared {
		t.Fatalf("sharing after removal: %+v, %v", list, err)
	}
	for stream.Receive() {
		if stream.Msg().GetBatch() != nil {
			t.Fatal("revoked account received an edit")
		}
	}
	if connect.CodeOf(stream.Err()) != connect.CodeNotFound {
		t.Fatalf("revoked stream finished with %v", stream.Err())
	}
	fixture.request(t, "two", http.MethodGet, attachmentPath, nil, http.StatusNotFound)
}

func TestKnowledgePageChatEntersConversationWorkspace(t *testing.T) {
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Knowledge = knowledge.New(app.Auth.DB, app.Blobs)
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, agent.Demo{}, 1, slog.Default())
	app.Agents.Knowledge = app.Knowledge
	ctx := t.Context()
	normal, err := app.CreateConversation(ctx, wikiRequest(fixture, "one", &v1.CreateConversationRequest{Title: "普通聊天"}))
	if err != nil {
		t.Fatal(err)
	}
	space, err := app.Knowledge.CreateSpace(ctx, "one", "团队手册", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := app.Knowledge.CreatePage(ctx, "one", space.ID, knowledge.CreatePageInput{Title: "部署文档"})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := app.OpenPageChat(ctx, wikiRequest(fixture, "one", &v1.KnowledgePageKey{SpaceId: space.ID, PageId: page.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Auth.DB.Client.Run.Create().SetID("wiki-private-turn").SetConversationID(chat.Msg.ConversationId).
		SetKind(run.KindOrdinary).SetState(run.StateRunning).SetPlanMode(false).SetStartedAt(1).SetSequence(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := app.ListConversationActivity(ctx, wikiRequest(fixture, "one", &v1.ListConversationActivityRequest{}))
	if err != nil || len(list.Msg.Activities) != 2 || !slices.ContainsFunc(list.Msg.Activities, func(item *v1.ConversationActivity) bool {
		return item.Id == normal.Msg.Conversation.Id
	}) || !slices.ContainsFunc(list.Msg.Activities, func(item *v1.ConversationActivity) bool {
		return item.Id == chat.Msg.ConversationId
	}) {
		t.Fatalf("public activity: %v, %v", list, err)
	}
	host := httptest.NewServer(app.Handler(app.Auth.Config))
	defer host.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := clarav1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc")
	stream, err := client.WatchConversationWorkspace(ctx, wikiRequest(fixture, "one", &v1.WatchConversationWorkspaceRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	snapshot := receiveStream(t, stream).GetSnapshot()
	if len(snapshot.GetEntries()) != 2 || !slices.ContainsFunc(snapshot.Entries, func(item *v1.ConversationWorkspaceEntry) bool {
		return item.GetConversation().GetId() == chat.Msg.ConversationId
	}) {
		t.Fatalf("conversation workspace omitted a knowledge chat: %v", snapshot)
	}
}

func wikiRequest[T any](fixture libraryFixture, actor string, body *T) *connect.Request[T] {
	req := connect.NewRequest(body)
	req.Header().Set("Authorization", "Bearer "+fixture.token[actor])
	return req
}
