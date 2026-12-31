package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/run"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	agent "clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/demo"
	knowledge "clara/internal/selected/knowledge/cloud"
	sharing "clara/internal/selected/sharing/cloud"
	blob "clara/internal/selected/storage/cloud"
	"clara/internal/selected/storage/cloud/api"
	"clara/internal/testutil/sharefixture"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestKnowledgeRPCMarkdownSource(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Knowledge = knowledge.New(fixture.app.Auth.DB, fixture.app.Blobs)
	host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
	defer host.Close()
	client := cloudv1connect.NewPagesServiceClient(host.Client(), host.URL+"/api/rpc")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	created, err := client.CreatePage(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgePageRequest{
		Title: "\u90e8\u7f72\u624b\u518c", Description: "\u53d1\u5e03\u8bf4\u660e", Tags: []string{"\u6d41\u7a0b"},
		Markdown: "# \u53d1\u5e03\u8bf4\u660e\n\n- \u56de\u6eda\n\n[\u5165\u53e3](https://example.com)",
	}))
	if err != nil {
		t.Fatal(err)
	}
	page := created.Msg
	stream, err := client.WatchPage(ctx, wikiRequest(fixture, "one", &v1.WatchKnowledgePageRequest{
		PageId: page.Id, SessionId: page.SessionId, ClientId: "one:editor-tab", AfterRevision: page.Revision,
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() || stream.Msg().GetPresence() == nil {
		t.Fatalf("initial stream presence: %v", stream.Err())
	}

	source := "\u53d1\u5e03\u8bf4\u660e\n========\n\n* \u56de\u6eda\n\n[\u5165\u53e3][release]\n\n[release]: https://example.com\n\n"
	apply := func(operation string, base int64, markdown *string, steps []string) (*connect.Response[v1.ApplyKnowledgePageStepsResponse], error) {
		return client.ApplyPageSteps(ctx, wikiRequest(fixture, "one", &v1.ApplyKnowledgePageStepsRequest{
			PageId: page.Id, SessionId: page.SessionId, BaseRevision: base, ClientId: "one:source-tab",
			OperationId: operation, Markdown: markdown, StepsJson: steps,
		}))
	}
	if _, err := apply("mixed-edit", page.Revision, &source, []string{`{"stepType":"replace","from":0,"to":0}`}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("mixed editing modes returned %v", err)
	}
	if _, err := apply("missing-edit", page.Revision, nil, nil); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("missing editing mode returned %v", err)
	}
	applied, err := apply("save-source", page.Revision, &source, nil)
	if err != nil {
		t.Fatal(err)
	}
	saved := applied.Msg.GetPage()
	if saved.GetMarkdown() != source || saved.GetDocumentJson() != page.DocumentJson || saved.GetRevision() != page.Revision+1 {
		t.Fatalf("source-only formatting should advance the revision of an equivalent document: %+v", saved)
	}
	if !stream.Receive() || stream.Msg().GetBatch().GetToRevision() != saved.Revision {
		t.Fatalf("editor stream did not receive the source edit: %+v, %v", stream.Msg(), stream.Err())
	}
	key := &v1.KnowledgePageKey{PageId: page.Id}
	reloaded, err := client.GetPage(ctx, wikiRequest(fixture, "one", key))
	if err != nil || reloaded.Msg.Markdown != source || reloaded.Msg.Description != page.Description || !slices.Equal(reloaded.Msg.Tags, page.Tags) {
		t.Fatalf("stored source or metadata changed: %+v, %v", reloaded, err)
	}
	replayed, err := apply("save-source", page.Revision, &source, nil)
	if err != nil || replayed.Msg.Page.Revision != saved.Revision {
		t.Fatalf("idempotent source retry: %+v, %v", replayed, err)
	}
	empty := ""
	if _, err := apply("save-source", page.Revision, &empty, nil); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("reused operation with different source returned %v", err)
	}
	if _, err := apply("stale-edit", page.Revision, &empty, nil); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale source edit returned %v", err)
	}
	cleared, err := apply("clear-source", saved.Revision, &empty, nil)
	if err != nil || cleared.Msg.Page.Markdown != "" || cleared.Msg.Page.Revision != saved.Revision+1 {
		t.Fatalf("explicit empty source did not clear the page: %+v, %v", cleared, err)
	}
	header, err := fixture.app.Blobs.Stat(ctx, "one", "/"+page.Title+".md")
	if err != nil {
		t.Fatal(err)
	}
	available := int(fixture.app.Blobs.FileLimit("text") - header.Size)
	oversize := strings.Repeat("a", available+1)
	if _, err := apply("large-edit", cleared.Msg.Page.Revision, &oversize, nil); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("oversize source returned %v", err)
	}
	const prefix = "a***\n\n```text\n"
	const suffix = "\n```"
	withinLimit := prefix + strings.Repeat("a", available-len(prefix)-len(suffix)) + suffix
	updated, err := apply("escaped-source", cleared.Msg.Page.Revision, &withinLimit, nil)
	if err != nil || updated.Msg.Page.Markdown != withinLimit {
		t.Fatalf("source is within the limit before serialization: %v", err)
	}
}

func TestKnowledgeRPCSharingAndLiveRevocation(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Knowledge = knowledge.New(fixture.app.Auth.DB, fixture.app.Blobs)
	host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
	defer host.Close()
	client := cloudv1connect.NewPagesServiceClient(host.Client(), host.URL+"/api/rpc")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	created, err := client.CreatePage(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgePageRequest{
		Title: "\u90e8\u7f72\u624b\u518c", Markdown: "\u53d1\u5e03\u8bf4\u660e",
	}))
	if err != nil {
		t.Fatal(err)
	}
	pageID := created.Msg.Id
	page := &v1.KnowledgePageKey{PageId: pageID}
	if _, err := client.GetPage(ctx, wikiRequest(fixture, "two", page)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("unshared page returned %v", err)
	}
	sharing := cloudv1connect.NewSharingServiceClient(host.Client(), host.URL+"/api/rpc")
	invite := createTestShareLink(t, sharing, fixture, &v1.ShareTarget{EntryId: pageID}, "editor")
	previews, err := sharing.PreviewShareLink(ctx, connect.NewRequest(&v1.PreviewShareLinkRequest{Token: invite.Token}))
	if err != nil || previews.Msg.Status != "active" || previews.Msg.Kind != "page" || previews.Msg.EntryId != "" {
		t.Fatalf("public space preview: %v, %v", previews, err)
	}
	if accepted := acceptTestShareLink(t, sharing, fixture, invite, "two"); accepted.EntryId != pageID {
		t.Fatalf("space destination: %v", accepted)
	}
	if err := fixture.app.Auth.DB.Account.UpdateOneID("two").ClearEmail().SetNostrPubkey(strings.Repeat("7ac1e029", 8)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	const tabTwo = "two:session-tab-two"
	stream, err := client.WatchPage(ctx, wikiRequest(fixture, "two", &v1.WatchKnowledgePageRequest{
		PageId: pageID, SessionId: created.Msg.SessionId, ClientId: tabTwo, AfterRevision: created.Msg.Revision,
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() || stream.Msg().GetPresence() == nil {
		t.Fatalf("initial stream presence: %v", stream.Err())
	}
	steps := &v1.ApplyKnowledgePageStepsRequest{
		PageId: pageID, SessionId: created.Msg.SessionId, BaseRevision: created.Msg.Revision, ClientId: tabTwo, OperationId: "operation-one",
		StepsJson: []string{"{\"stepType\":\"replace\",\"from\":5,\"to\":5,\"slice\":{\"content\":[{\"type\":\"text\",\"text\":\"\u4e0e\u56de\u6eda\"}]}}"},
	}
	if _, err := client.ApplyPageSteps(ctx, wikiRequest(fixture, "one", steps)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("spoofed tab ID returned %v", err)
	}
	steps.ClientId = "one:session-tab-one"
	applied, err := client.ApplyPageSteps(ctx, wikiRequest(fixture, "one", steps))
	if err != nil || applied.Msg.Page.Markdown != "\u53d1\u5e03\u8bf4\u660e\u4e0e\u56de\u6eda" {
		t.Fatalf("apply: %+v, %v", applied, err)
	}
	if !stream.Receive() || stream.Msg().GetBatch().GetToRevision() != applied.Msg.Page.Revision {
		t.Fatalf("viewer did not receive committed edit: %+v, %v", stream.Msg(), stream.Err())
	}
	search, err := client.SearchPages(ctx, wikiRequest(fixture, "two", &v1.SearchKnowledgePagesRequest{Query: "\u90e8\u7f72"}))
	if err != nil || len(search.Msg.Hits) != 1 || search.Msg.Hits[0].Page.Id != pageID || search.Msg.Hits[0].Snippet != "" ||
		search.Msg.Hits[0].Page.Markdown != "" {
		t.Fatalf("title search after edit: %+v, %v", search, err)
	}
	bodyHits, err := client.SearchPages(ctx, wikiRequest(fixture, "two", &v1.SearchKnowledgePagesRequest{Query: "\u56de\u6eda"}))
	if err != nil || len(bodyHits.Msg.Hits) != 0 {
		t.Fatalf("body search after edit: %+v, %v", bodyHits, err)
	}
	draft := "pending"
	cursor := &v1.UpdateKnowledgePagePresenceRequest{
		PageId: pageID, SessionId: created.Msg.SessionId, ClientId: tabTwo, Revision: applied.Msg.Page.Revision, Field: "description", Draft: &draft,
	}
	if _, err := client.UpdatePagePresence(ctx, wikiRequest(fixture, "two", cursor)); err != nil {
		t.Fatal(err)
	}
	observer, err := client.WatchPage(ctx, wikiRequest(fixture, "one", &v1.WatchKnowledgePageRequest{
		PageId: pageID, SessionId: created.Msg.SessionId, ClientId: steps.ClientId, AfterRevision: applied.Msg.Page.Revision,
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	checkDraft := func(want string) {
		t.Helper()
		if !observer.Receive() {
			t.Fatal(observer.Err())
		}
		peers := observer.Msg().GetPresence().GetViewers()
		if len(peers) != 1 || peers[0].ClientId != tabTwo || peers[0].Name != "7ac1e029" || peers[0].GetDraft() != want {
			t.Fatalf("expected draft %q, got %v", want, peers)
		}
	}
	checkDraft(draft)
	if _, err := fixture.app.Blobs.UpdateMember(ctx, "one", pageID, "two", blob.ShareViewer); err != nil {
		t.Fatal(err)
	}
	checkDraft("")
	if _, err := client.UpdatePagePresence(ctx, wikiRequest(fixture, "two", cursor)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("viewer draft: %v", err)
	}
	fixture.request(t, "two", http.MethodPost, "/api/pages/"+pageID+"/attachments?name=file.txt", []byte("retired"), http.StatusNotFound)
	if err := fixture.app.Blobs.RemoveMember(ctx, "one", pageID, "two"); err != nil {
		t.Fatal(err)
	}
	for stream.Receive() {
		if stream.Msg().GetBatch() != nil {
			t.Fatal("revoked account received an edit")
		}
	}
	if connect.CodeOf(stream.Err()) != connect.CodeNotFound {
		t.Fatalf("revoked stream finished with %v", stream.Err())
	}
}

func TestKnowledgePageChatEntersConversationWorkspace(t *testing.T) {
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Knowledge = knowledge.New(app.Auth.DB, app.Blobs)
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, demo.Fixture{}, 1, slog.Default()).Services
	app.Agents.Knowledge = app.Knowledge
	ctx := t.Context()
	normal, err := app.endpoints().CreateConversation(ctx, wikiRequest(fixture, "one", &v1.CreateConversationRequest{Title: "\u666e\u901a\u804a\u5929"}))
	if err != nil {
		t.Fatal(err)
	}
	space, err := app.Blobs.CreateLibraryNode(ctx, "one", "folder", "\u56e2\u961f\u624b\u518c", "root")
	if err != nil {
		t.Fatal(err)
	}
	page, err := app.Knowledge.CreatePage(ctx, "one", knowledge.CreatePageInput{ParentID: space.ID, Title: "\u90e8\u7f72\u6587\u6863"})
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := structpb.NewStruct(map[string]any{"context": map[string]any{"kind": "knowledge", "pageId": page.ID}})
	chat, err := app.endpoints().CreateConversation(ctx, wikiRequest(fixture, "one", &v1.CreateConversationRequest{Meta: meta}))
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Auth.DB.Client.Run.Create().SetID("wiki-private-turn").SetConversationID(chat.Msg.Conversation.Id).
		SetKind(run.KindOrdinary).SetState(run.StateRunning).SetPlanMode(false).SetStartedAt(1).SetSequence(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := app.endpoints().ListConversationActivity(ctx, wikiRequest(fixture, "one", &v1.ListConversationActivityRequest{}))
	if err != nil || len(list.Msg.Activities) != 2 || !slices.ContainsFunc(list.Msg.Activities, func(item *v1.ConversationActivity) bool {
		return item.Id == normal.Msg.Conversation.Id
	}) || !slices.ContainsFunc(list.Msg.Activities, func(item *v1.ConversationActivity) bool {
		return item.Id == chat.Msg.Conversation.Id
	}) {
		t.Fatalf("public activity: %v, %v", list, err)
	}
	host := httptest.NewServer(app.Handler(app.Auth.Config))
	defer host.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := cloudv1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc")
	stream, err := client.WatchConversationWorkspace(ctx, wikiRequest(fixture, "one", &v1.WatchConversationWorkspaceRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	snapshot := receiveStream(t, stream).GetSnapshot()
	if len(snapshot.GetEntries()) != 2 || !slices.ContainsFunc(snapshot.Entries, func(item *v1.ConversationWorkspaceEntry) bool {
		return item.GetConversation().GetId() == chat.Msg.Conversation.Id
	}) {
		t.Fatalf("conversation workspace omitted a knowledge chat: %v", snapshot)
	}
}

func wikiRequest[T any](fixture libraryFixture, actor string, body *T) *connect.Request[T] {
	req := connect.NewRequest(body)
	req.Header().Set("Authorization", "Bearer "+fixture.token[actor])
	return req
}

func TestDocumentPresenceAndExternalUpdates(t *testing.T) {
	f := testLibrary(t, 0)
	s := knowledge.New(f.app.Auth.DB, f.app.Blobs)
	f.app.Knowledge = s
	host := httptest.NewServer(f.app.Handler(f.app.Auth.Config))
	defer host.Close()
	client := cloudv1connect.NewPagesServiceClient(host.Client(), host.URL+"/api/rpc")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	page, err := client.CreatePage(ctx, wikiRequest(f, "one", &v1.CreateKnowledgePageRequest{
		Kind: "memory", Title: "Checklist", Markdown: "Draft",
	}))
	if err != nil {
		t.Fatal(err)
	}
	p := page.Msg
	if p.Kind != "memory" || p.SessionId == "" || !p.CanRename {
		t.Fatalf("created document: %+v", p)
	}
	const a, b = "one:editor-window-a", "one:editor-window-b"
	watch := func(clientID string) *connect.ServerStreamForClient[v1.WatchKnowledgePageResponse] {
		stream, err := client.WatchPage(ctx, wikiRequest(f, "one", &v1.WatchKnowledgePageRequest{PageId: p.Id, ClientId: clientID, SessionId: p.SessionId}))
		if err != nil {
			t.Fatal(err)
		}
		if !stream.Receive() || stream.Msg().GetPresence() == nil {
			t.Fatalf("no initial presence: %v", stream.Err())
		}
		return stream
	}
	first := watch(a)
	defer first.Close()
	second := watch(b)
	defer second.Close()
	if !first.Receive() || len(first.Msg().GetPresence().GetViewers()) != 1 {
		t.Fatalf("new peer: %v", first.Err())
	}
	for _, field := range []string{"title", "description", "tags", "frontmatter"} {
		draft := "pending " + field
		_, err = client.UpdatePagePresence(ctx, wikiRequest(f, "one", &v1.UpdateKnowledgePagePresenceRequest{
			PageId: p.Id, SessionId: p.SessionId, ClientId: b, Mode: "source", Field: field, Draft: &draft, Anchor: 2, Head: 4,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if !first.Receive() {
			t.Fatal(first.Err())
		}
		peers := first.Msg().GetPresence().GetViewers()
		if len(peers) != 1 || peers[0].Name != "one" || peers[0].GetDraft() != draft || peers[0].Field != field || peers[0].Anchor != 2 || peers[0].Head != 4 {
			t.Fatalf("selection and draft for %s: %+v", field, peers)
		}
	}
	raw, err := f.app.Blobs.Read(ctx, "one", "/Checklist.md")
	if err != nil || strings.Contains(string(raw), "pending") {
		t.Fatalf("draft persisted: %v, %q", err, raw)
	}
	custom := `{"nested":{"priority":2}}`
	meta := &v1.UpdateKnowledgePageRequest{
		PageId: p.Id, SessionId: p.SessionId, Title: "Shared", Description: "Notes", Tags: []string{"test"}, BaseMetadataRevision: &p.MetadataRevision, FrontmatterJson: &custom,
	}
	if _, err = client.UpdatePage(ctx, wikiRequest(f, "one", meta)); err != nil {
		t.Fatal(err)
	}
	if !first.Receive() {
		t.Fatal(first.Err())
	}
	snapshot := first.Msg().GetPage()
	if snapshot == nil || snapshot.Title != meta.Title || snapshot.Description != meta.Description || snapshot.FrontmatterJson != custom ||
		!slices.Equal(snapshot.Tags, meta.Tags) || snapshot.SessionId != p.SessionId || snapshot.MetadataRevision != 1 || snapshot.Revision != 0 {
		t.Fatalf("metadata snapshot: %v", snapshot)
	}
	if _, err = client.UpdatePage(ctx, wikiRequest(f, "one", meta)); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale update: %v", err)
	}
	raw, err = f.app.Blobs.Read(ctx, "one", "/Shared.md")
	if err != nil {
		t.Fatal(err)
	}
	start := uint32(len(raw) - len(p.Markdown))
	stop, err := s.BeginAgentEdit(ctx, "one", p.Id, "Tool", start, uint32(len(raw)))
	if err != nil || stop == nil {
		t.Fatalf("agent: %v", err)
	}
	err = f.app.Blobs.Write(ctx, "one", "/Shared.md", []byte("---\ntype: memory\ntitle: Shared\n---\nExternal"), 0600, false, true)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	if !first.Receive() {
		t.Fatal(first.Err())
	}
	if !slices.ContainsFunc(first.Msg().GetPresence().GetViewers(), func(viewer *v1.KnowledgePagePresence) bool {
		return viewer.Agent && viewer.Name == "Tool" && viewer.Anchor == 0 && viewer.Head == uint32(len(p.Markdown))
	}) {
		t.Fatalf("missing agent activity: %v", first.Msg())
	}
	if !first.Receive() {
		t.Fatal(first.Err())
	}
	reset := first.Msg().GetPage()
	if reset == nil || reset.SessionId == p.SessionId || reset.Markdown != "External" {
		t.Fatalf("external write: %v", first.Msg())
	}
	if _, err := client.UpdatePagePresence(ctx, wikiRequest(f, "one", &v1.UpdateKnowledgePagePresenceRequest{PageId: p.Id, ClientId: b, SessionId: p.SessionId})); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("expired presence: %v", err)
	}
}

func TestKnowledgeRenameThroughLibrary(t *testing.T) {
	f := testLibrary(t, 0)
	ctx := t.Context()
	s := knowledge.New(f.app.Auth.DB, f.app.Blobs)
	f.app.Knowledge = s
	change := func(actor, id, name string, status int) blob.LibraryEntry {
		t.Helper()
		data, err := json.Marshal(storageapi.LibraryNodeInput{Name: &name})
		if err != nil {
			t.Fatal(err)
		}
		reply := f.request(t, actor, http.MethodPatch, "/api/library/entry?id="+id, data, status)
		var item blob.LibraryEntry
		if status == http.StatusOK {
			if err := json.Unmarshal(reply.Body.Bytes(), &item); err != nil {
				t.Fatal(err)
			}
		}
		return item
	}
	for _, kind := range []string{"page", "memory", "skill"} {
		t.Run(kind, func(t *testing.T) {
			page, err := s.CreatePage(ctx, "one", knowledge.CreatePageInput{Kind: kind, Title: kind, Markdown: "Keep this body", Description: "Persistent", Tags: []string{"guide"}})
			if err != nil {
				t.Fatal(err)
			}
			folder, err := s.Blobs.CreateLibraryNode(ctx, "one", "folder", "Folder "+kind, "root")
			if err != nil {
				t.Fatal(err)
			}
			sharefixture.Join(t, ctx, s.Blobs, "one", "two", sharing.ShareTarget{EntryID: page.ID}, blob.ShareEditor)
			change("two", page.ID, "Blocked "+kind, http.StatusForbidden)
			shared, err := s.GetPage(ctx, "two", page.ID)
			if err != nil || shared.CanRename || shared.Role != blob.ShareEditor {
				t.Fatalf("direct share: %+v, %v", shared, err)
			}
			_, err = s.UpdatePage(ctx, "two", page.ID, knowledge.UpdatePageInput{
				SessionID: shared.SessionID, BaseMetadataRevision: &shared.MetadataRevision, Title: "Blocked " + kind,
			})
			if !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("direct editor renamed share: %v", err)
			}
			name := "New " + kind
			file := name + ".md"
			if kind == "skill" {
				file = name
			}
			item := change("one", page.ID, name, http.StatusOK)
			if item.ID != page.ID || item.Name != file || item.Kind != page.Kind {
				t.Fatalf("renamed library entry: %+v", item)
			}
			reload, err := s.Changes(ctx, "two", page.ID, page.SessionID, page.Revision, page.MetadataRevision)
			if err != nil || !reload.Reset || reload.Page.SessionID == page.SessionID || reload.Page.Title != name ||
				reload.Page.Description != page.Description || reload.Page.Markdown != page.Markdown || !slices.Equal(reload.Page.Tags, page.Tags) {
				t.Fatalf("editor after library rename: %+v, %v", reload, err)
			}
			update := "discard"
			_, err = s.Apply(ctx, "one", page.ID, knowledge.ApplyInput{SessionID: page.SessionID, ClientID: "editor", OperationID: "before-rename", Markdown: &update})
			if !errors.Is(err, knowledge.ErrConflict) {
				t.Fatalf("stale editor wrote after rename: %v", err)
			}
			other, err := s.CreatePage(ctx, "one", knowledge.CreatePageInput{Title: "Occupied " + kind, Kind: kind})
			if err != nil {
				t.Fatal(err)
			}
			change("one", page.ID, other.Title, http.StatusConflict)
			stable, err := s.GetPage(ctx, "one", page.ID)
			if err != nil || stable.Title != name || stable.SessionID != reload.Page.SessionID {
				t.Fatalf("failed rename changed document: %+v %v", stable, err)
			}
			if err := s.Blobs.RemoveMember(ctx, "one", page.ID, "two"); err != nil {
				t.Fatal(err)
			}
			if err := s.Blobs.MoveLibraryNodes(ctx, "one", []string{page.ID}, folder.ID); err != nil {
				t.Fatal(err)
			}
			sharefixture.Join(t, ctx, s.Blobs, "one", "two", sharing.ShareTarget{EntryID: folder.ID}, blob.ShareEditor)
			renamed := change("two", page.ID, "Inherited "+kind, http.StatusOK)
			p, err := s.GetPage(ctx, "two", renamed.ID)
			if err != nil || !p.CanRename || p.Title != "Inherited "+kind || p.ParentID != folder.ID || p.Markdown != page.Markdown {
				t.Fatalf("inherited rename: %+v %v", p, err)
			}
			if _, err := s.Blobs.UpdateMember(ctx, "one", folder.ID, "two", blob.ShareViewer); err != nil {
				t.Fatal(err)
			}
			change("two", page.ID, "Forbidden "+kind, http.StatusForbidden)
			_, err = s.Apply(ctx, "two", p.ID, knowledge.ApplyInput{SessionID: p.SessionID, ClientID: "editor", OperationID: "denied", Markdown: &update})
			if !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("viewer applied an edit: %v", err)
			}
		})
	}
}
