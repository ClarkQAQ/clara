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

	"clara/internal/agent"
	"clara/internal/db/ent/run"
	"clara/internal/knowledge"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"clara/internal/runtimesettings"
	"connectrpc.com/connect"
)

func TestKnowledgeRPCUsesFlatPages(t *testing.T) {
	fixture := testLibrary(t, 0)
	fixture.app.Knowledge = knowledge.New(fixture.app.Auth.DB, fixture.app.Blobs)
	host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
	defer host.Close()
	client := cloudv1connect.NewKnowledgeSpacesServiceClient(host.Client(), host.URL+"/api/rpc", connect.WithProtoJSON())
	ctx := t.Context()

	space, err := client.CreateSpace(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgeSpaceRequest{Name: "Handbook"}))
	if err != nil {
		t.Fatal(err)
	}
	spaceID := space.Msg.Id
	page, err := client.CreatePage(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgePageRequest{SpaceId: spaceID, Title: "Overview"}))
	if err != nil {
		t.Fatal(err)
	}
	pageID := page.Msg.Id
	if _, err := client.ListPages(ctx, wikiRequest(fixture, "one", &v1.ListKnowledgePagesRequest{SpaceId: spaceID, ParentId: pageID})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("list child pages: %v", err)
	}
	if _, err := client.CreatePage(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgePageRequest{SpaceId: spaceID, ParentId: pageID, Title: "Nested"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("create child page: %v", err)
	}
	if _, err := client.UpdatePage(ctx, wikiRequest(fixture, "one", &v1.UpdateKnowledgePageRequest{SpaceId: spaceID, PageId: pageID, ParentId: "parent", Title: "Nested"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("move page under a parent: %v", err)
	}

	if err := fixture.app.Auth.DB.WikiPage.UpdateOneID(pageID).SetParentID("former-parent").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	pages, err := client.ListPages(ctx, wikiRequest(fixture, "one", &v1.ListKnowledgePagesRequest{SpaceId: spaceID}))
	if err != nil || len(pages.Msg.Pages) != 1 || pages.Msg.Pages[0].Id != pageID || pages.Msg.Pages[0].GetParentId() != "" {
		t.Fatalf("flat page list: %v, %v", pages, err)
	}
}

func TestKnowledgeRPCSpaceMarkdown(t *testing.T) {
	fixture := testLibrary(t, 0)
	service := knowledge.New(fixture.app.Auth.DB, fixture.app.Blobs)
	fixture.app.Knowledge = service
	host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
	defer host.Close()
	client := cloudv1connect.NewKnowledgeSpacesServiceClient(host.Client(), host.URL+"/api/rpc", connect.WithProtoJSON())
	ctx := t.Context()
	const description = "\u76ee\u5f55\u6458\u8981"
	created, err := client.CreateSpace(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgeSpaceRequest{Name: "\u56e2\u961f\u624b\u518c", Description: description}))
	if err != nil {
		t.Fatal(err)
	}
	key := &v1.KnowledgeSpaceKey{SpaceId: created.Msg.Id}
	initial, err := client.GetSpace(ctx, wikiRequest(fixture, "one", key))
	if err != nil || initial.Msg.Markdown == nil || initial.Msg.GetMarkdown() != "" {
		t.Fatalf("initial space detail: %+v, %v", initial, err)
	}

	const agentSource = "~~~sh`legacy\nprintf hi\n~~~\n"
	name := "/" + key.SpaceId + "/space.md"
	_, digest, err := service.StorageRead(ctx, "one", name)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("---\ntype: Knowledge Space\ntitle: \u56e2\u961f\u624b\u518c\ndescription: " + description + "\ncustom: agent-metadata\n---\n" + agentSource)
	if err := service.StorageWrite(ctx, "one", name, raw, false, true, digest, "agent-space-edit"); err != nil {
		t.Fatal(err)
	}
	afterAgent, err := client.GetSpace(ctx, wikiRequest(fixture, "one", key))
	if err != nil || afterAgent.Msg.GetMarkdown() != agentSource || afterAgent.Msg.MetadataRevision <= initial.Msg.MetadataRevision {
		t.Fatalf("agent source and version: %+v, %v", afterAgent, err)
	}
	list, err := client.ListSpaces(ctx, wikiRequest(fixture, "one", &v1.ListKnowledgeSpacesRequest{}))
	if err != nil || len(list.Msg.Spaces) != 1 || list.Msg.Spaces[0].Markdown != nil || list.Msg.Spaces[0].Description != description {
		t.Fatalf("summary should return only space metadata: %+v, %v", list, err)
	}

	const newName = "\u53d1\u5e03\u624b\u518c"
	update := func(actor string, base *int64, markdown *string) (*connect.Response[v1.KnowledgeSpace], error) {
		return client.UpdateSpace(ctx, wikiRequest(fixture, actor, &v1.UpdateKnowledgeSpaceRequest{
			SpaceId: key.SpaceId, Name: newName, Description: description, BaseMetadataRevision: base, Markdown: markdown,
		}))
	}
	source := "\u53d1\u5e03\u6d41\u7a0b\r\n========\r\n\r\n* \u9a8c\u8bc1\r\n\r\n"
	if _, err := update("one", nil, &source); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("source with missing base returned %v", err)
	}
	if _, err := update("one", &initial.Msg.MetadataRevision, &source); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("source with stale base returned %v", err)
	}
	sharing := cloudv1connect.NewSharingServiceClient(host.Client(), host.URL+"/api/rpc")
	invite := createTestShareLink(t, sharing, fixture, &v1.ShareTarget{SpaceId: key.SpaceId}, "editor")
	acceptTestShareLink(t, sharing, fixture, invite, "two")
	sharedSpace, err := client.GetSpace(ctx, wikiRequest(fixture, "two", key))
	if err != nil || sharedSpace.Msg.GetMarkdown() != agentSource {
		t.Fatalf("member should see source: %+v, %v", sharedSpace, err)
	}
	if _, err := update("two", &afterAgent.Msg.MetadataRevision, &source); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("editor source update returned %v", err)
	}

	renamed, err := update("one", &afterAgent.Msg.MetadataRevision, nil)
	if err != nil || renamed.Msg.Name != newName || renamed.Msg.GetMarkdown() != agentSource {
		t.Fatalf("metadata-only update should preserve legacy source: %+v, %v", renamed, err)
	}
	for _, invalid := range []string{"\x00", strings.Repeat("a", fixture.app.Blobs.Limits().WikiBytes+1), agentSource + "changed"} {
		if _, err := update("one", &renamed.Msg.MetadataRevision, &invalid); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("invalid Markdown was not rejected: %v", err)
		}
	}
	saved, err := update("one", &renamed.Msg.MetadataRevision, &source)
	if err != nil || saved.Msg.GetMarkdown() != source || saved.Msg.Description != description {
		t.Fatalf("saved Markdown: %+v, %v", saved, err)
	}
	stored, _, err := service.StorageRead(ctx, "one", name)
	if err != nil || !strings.HasSuffix(string(stored), "---\n"+source) || !strings.Contains(string(stored), "custom: agent-metadata\n") {
		t.Fatalf("space.md lost content or metadata: %q, %v", stored, err)
	}
	empty := ""
	cleared, err := update("one", &saved.Msg.MetadataRevision, &empty)
	if err != nil || cleared.Msg.Markdown == nil || cleared.Msg.GetMarkdown() != "" || cleared.Msg.Description != description {
		t.Fatalf("clear should keep only the metadata: %+v, %v", cleared, err)
	}
}

func TestKnowledgeRPCMarkdownSource(t *testing.T) {
	fixture := testLibrary(t, 0)
	// The stored document includes the OKF header in addition to the Markdown.
	settings, err := runtimesettings.Open(t.Context(), fixture.app.Auth.DB)
	if err != nil {
		t.Fatal(err)
	}
	fixture.app.Blobs.UseRuntimeSettings(settings)
	fixture.app.Knowledge = knowledge.New(fixture.app.Auth.DB, fixture.app.Blobs)
	host := httptest.NewServer(fixture.app.Handler(fixture.app.Auth.Config))
	defer host.Close()
	client := cloudv1connect.NewKnowledgeSpacesServiceClient(host.Client(), host.URL+"/api/rpc")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	space, err := client.CreateSpace(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgeSpaceRequest{Name: "\u56e2\u961f\u624b\u518c"}))
	if err != nil {
		t.Fatal(err)
	}
	created, err := client.CreatePage(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgePageRequest{
		SpaceId: space.Msg.Id, Title: "\u90e8\u7f72\u624b\u518c", Description: "\u53d1\u5e03\u8bf4\u660e", Tags: []string{"\u6d41\u7a0b"},
		Markdown: "# \u53d1\u5e03\u8bf4\u660e\n\n- \u56de\u6eda\n\n[\u5165\u53e3](https://example.com)",
	}))
	if err != nil {
		t.Fatal(err)
	}
	page := created.Msg
	stream, err := client.WatchPage(ctx, wikiRequest(fixture, "one", &v1.WatchKnowledgePageRequest{
		SpaceId: page.SpaceId, PageId: page.Id, ClientId: "one:legacy-tab", AfterRevision: page.Revision,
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
			SpaceId: page.SpaceId, PageId: page.Id, BaseRevision: base, ClientId: "one:source-tab",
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
		t.Fatalf("legacy stream did not receive the source edit: %+v, %v", stream.Msg(), stream.Err())
	}
	key := &v1.KnowledgePageKey{SpaceId: page.SpaceId, PageId: page.Id}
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
	oversize := strings.Repeat("a", fixture.app.Blobs.Limits().WikiBytes+1)
	if _, err := apply("large-edit", cleared.Msg.Page.Revision, &oversize, nil); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("oversize source returned %v", err)
	}
	const prefix = "a***\n\n```text\n"
	const suffix = "\n```"
	withinLimit := prefix + strings.Repeat("a", fixture.app.Blobs.Limits().WikiBytes-len(prefix)-len(suffix)) + suffix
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
	client := cloudv1connect.NewKnowledgeSpacesServiceClient(host.Client(), host.URL+"/api/rpc")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	newSpace, err := client.CreateSpace(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgeSpaceRequest{Name: "\u56e2\u961f\u624b\u518c"}))
	if err != nil {
		t.Fatal(err)
	}
	spaceID := newSpace.Msg.Id
	created, err := client.CreatePage(ctx, wikiRequest(fixture, "one", &v1.CreateKnowledgePageRequest{
		SpaceId: spaceID, Title: "\u90e8\u7f72\u624b\u518c", Markdown: "\u53d1\u5e03\u8bf4\u660e",
	}))
	if err != nil {
		t.Fatal(err)
	}
	pageID := created.Msg.Id
	page := &v1.KnowledgePageKey{SpaceId: spaceID, PageId: pageID}
	if _, err := client.GetPage(ctx, wikiRequest(fixture, "two", page)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("unshared page returned %v", err)
	}
	sharing := cloudv1connect.NewSharingServiceClient(host.Client(), host.URL+"/api/rpc")
	invite := createTestShareLink(t, sharing, fixture, &v1.ShareTarget{SpaceId: spaceID}, "editor")
	previews, err := sharing.PreviewShareLink(ctx, connect.NewRequest(&v1.PreviewShareLinkRequest{Token: invite.Token}))
	if err != nil || previews.Msg.Status != "active" || previews.Msg.Kind != "space" || previews.Msg.SpaceId != "" {
		t.Fatalf("public space preview: %v, %v", previews, err)
	}
	if accepted := acceptTestShareLink(t, sharing, fixture, invite, "two"); accepted.SpaceId != spaceID {
		t.Fatalf("space destination: %v", accepted)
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
		search.Msg.Hits[0].Page.Revision != applied.Msg.Page.Revision {
		t.Fatalf("title search after edit: %+v, %v", search, err)
	}
	bodyHits, err := client.SearchPages(ctx, wikiRequest(fixture, "two", &v1.SearchKnowledgePagesRequest{Query: "\u56de\u6eda"}))
	if err != nil || len(bodyHits.Msg.Hits) != 0 {
		t.Fatalf("body search after edit: %+v, %v", bodyHits, err)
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

func TestKnowledgeAttachmentUploadRetry(t *testing.T) {
	fixture := testLibrary(t, 0)
	service := knowledge.New(fixture.app.Auth.DB, fixture.app.Blobs)
	fixture.app.Knowledge = service
	ctx := t.Context()
	space, err := service.CreateSpace(ctx, "one", "Manuals", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := service.CreatePage(ctx, "one", space.ID, knowledge.CreatePageInput{Title: "Runbook"})
	if err != nil {
		t.Fatal(err)
	}
	handler := fixture.app.Handler(fixture.app.Auth.Config)
	route := "/api/knowledge/spaces/" + space.ID + "/pages/" + page.ID + "/attachments?name=file.txt"
	upload := func(key string) knowledge.Attachment {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, route, strings.NewReader("attachment fixture")).WithContext(ctx)
		request.Header.Set("Authorization", "Bearer "+fixture.token["one"])
		if key != "" {
			request.Header.Set("Idempotency-Key", key)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusCreated {
			t.Fatalf("upload returned %d: %s", response.Code, response.Body.String())
		}
		var file knowledge.Attachment
		if err := json.Unmarshal(response.Body.Bytes(), &file); err != nil || file.ID == "" {
			t.Fatalf("upload response: %+v, %v", file, err)
		}
		return file
	}
	first := upload("attachment-request")
	if retried := upload("attachment-request"); retried != first {
		t.Fatalf("retry changed attachment %+v to %+v", first, retried)
	}
	if standalone := upload(""); standalone.ID == first.ID {
		t.Fatal("a new upload reused an earlier attachment")
	}
	if files, err := service.ListAttachments(ctx, "one", space.ID, page.ID); err != nil || len(files) != 2 || !slices.Contains(files, first) {
		t.Fatalf("attachments after two uploads and one retry: %+v, %v", files, err)
	}
}

func TestKnowledgePageChatEntersConversationWorkspace(t *testing.T) {
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Knowledge = knowledge.New(app.Auth.DB, app.Blobs)
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, agent.Demo{}, 1, slog.Default())
	app.Agents.Knowledge = app.Knowledge
	ctx := t.Context()
	normal, err := app.CreateConversation(ctx, wikiRequest(fixture, "one", &v1.CreateConversationRequest{Title: "\u666e\u901a\u804a\u5929"}))
	if err != nil {
		t.Fatal(err)
	}
	space, err := app.Knowledge.CreateSpace(ctx, "one", "\u56e2\u961f\u624b\u518c", "")
	if err != nil {
		t.Fatal(err)
	}
	page, err := app.Knowledge.CreatePage(ctx, "one", space.ID, knowledge.CreatePageInput{Title: "\u90e8\u7f72\u6587\u6863"})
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
	client := cloudv1connect.NewCloudServiceClient(host.Client(), host.URL+"/api/rpc")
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
