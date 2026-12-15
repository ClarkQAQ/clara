package server

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"clara/internal/agent"
	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/ent/run"
	"clara/internal/db/entstore"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/rpc/cloud/v1/cloudv1connect"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func testConversationStreams(t *testing.T, store *entstore.Store) (libraryFixture, cloudv1connect.CloudServiceClient) {
	t.Helper()
	fixture := testLibraryWithStore(t, config.Env{
		DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20, SessionTTL: time.Hour,
	}, store)
	app := fixture.app
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, agent.Demo{}, 1, slog.Default())
	http := httptest.NewServer(app.Handler(config.Env{}))
	t.Cleanup(http.Close)
	return fixture, cloudv1connect.NewCloudServiceClient(http.Client(), http.URL+"/api/rpc", connect.WithProtoJSON())
}

func receiveStream[T any](t *testing.T, stream *connect.ServerStreamForClient[T]) *T {
	t.Helper()
	if !stream.Receive() {
		t.Fatalf("stream ended: %v", stream.Err())
	}
	return stream.Msg()
}

func TestConversationWorkspaceStreamsChangesAndRecovers(t *testing.T) {
	forEachServerDatabase(t, checkConversationWorkspaceStreamsChangesAndRecovers)
}

func checkConversationWorkspaceStreamsChangesAndRecovers(t *testing.T, store *entstore.Store) {
	fixture, client := testConversationStreams(t, store)
	app := fixture.app
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	owner, other := fixture.token["one"], fixture.token["two"]
	second, err := app.Auth.Issue(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	watch := func(ctx context.Context, token string) *connect.ServerStreamForClient[v1.WatchConversationWorkspaceResponse] {
		t.Helper()
		stream, err := client.WatchConversationWorkspace(ctx, preferenceRequest(&v1.WatchConversationWorkspaceRequest{}, token))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stream.Close() })
		return stream
	}
	if anonymous := watch(ctx, ""); anonymous.Receive() || connect.CodeOf(anonymous.Err()) != connect.CodeUnauthenticated {
		t.Fatalf("anonymous stream: %v", anonymous.Err())
	}
	first := watch(ctx, owner)
	if snapshot := receiveStream(t, first).GetSnapshot(); snapshot == nil || len(snapshot.Entries) != 0 {
		t.Fatalf("initial snapshot: %v", snapshot)
	}
	secondCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	device := watch(secondCtx, second)
	if snapshot := receiveStream(t, device).GetSnapshot(); snapshot == nil || len(snapshot.Entries) != 0 {
		t.Fatalf("second device snapshot: %v", snapshot)
	}
	create := func(token, title string, temporary bool) string {
		t.Helper()
		result, err := app.CreateConversation(ctx, preferenceRequest(&v1.CreateConversationRequest{Title: title, Temporary: temporary}, token))
		if err != nil {
			t.Fatal(err)
		}
		return result.Msg.Conversation.Id
	}
	foreign := create(other, "\u5176\u4ed6\u8d26\u53f7", false)
	temporary := create(owner, "\u4e34\u65f6\u804a\u5929", true)
	id := create(second, "\u8de8\u8bbe\u5907", false)
	for _, stream := range []*connect.ServerStreamForClient[v1.WatchConversationWorkspaceResponse]{first, device} {
		changes := receiveStream(t, stream).GetChanges()
		if len(changes.GetUpserts()) != 1 || changes.Upserts[0].GetConversation().GetId() != id || changes.Upserts[0].GetActivity().GetId() != id {
			t.Fatalf("unexpected entries after creation: %v", changes)
		}
	}
	otherStream := watch(ctx, other)
	if entries := receiveStream(t, otherStream).GetSnapshot().GetEntries(); len(entries) != 1 || entries[0].GetConversation().GetId() != foreign {
		t.Fatalf("foreign account snapshot: %v", entries)
	}

	writeReply := func(id, turn, key, body string) int64 {
		t.Helper()
		var sequence int64
		err := app.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
			if err := tx.Run.Create().SetID(turn).SetConversationID(id).SetKind(run.KindOrdinary).
				SetState(run.StateCompleted).SetPlanMode(false).SetStartedAt(1).SetSequence(1).Exec(ctx); err != nil {
				return err
			}
			row, err := tx.Message.Create().SetKey(key).SetConversationID(id).SetTurnID(turn).
				SetRole("assistant").SetBody(body).SetCreatedAt(1).Save(ctx)
			if err != nil {
				return err
			}
			sequence = row.ID
			app.Auth.DB.NotifyAccountActivityAfterCommit(tx, "one")
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return sequence
	}
	sequence := writeReply(id, "sync-turn", "sync-reply", "\u65b0\u56de\u590d")
	if changes := receiveStream(t, device).GetChanges(); len(changes.GetUpserts()) != 1 || changes.Upserts[0].GetActivity().GetPreview() != "\u65b0\u56de\u590d" {
		t.Fatalf("reply was not pushed: %v", changes)
	}
	if _, err := app.MarkConversationRead(ctx, preferenceRequest(&v1.MarkConversationReadRequest{Id: id, ThroughMessageSequence: sequence}, owner)); err != nil {
		t.Fatal(err)
	}
	if changes := receiveStream(t, device).GetChanges(); len(changes.GetUpserts()) != 1 || changes.Upserts[0].GetActivity().GetReadSequence() != sequence {
		t.Fatalf("read state was not pushed: %v", changes)
	}
	for _, locked := range []bool{true, false} {
		if _, err := app.SetConversationLocked(ctx, preferenceRequest(&v1.SetConversationLockedRequest{Id: id, Locked: locked}, owner)); err != nil {
			t.Fatal(err)
		}
		changes := receiveStream(t, device).GetChanges()
		if len(changes.GetUpserts()) != 1 || changes.Upserts[0].GetActivity().GetLocked() != locked {
			t.Fatalf("lock state %t was not pushed: %v", locked, changes)
		}
	}
	for _, pinned := range []bool{true, false} {
		result, err := app.SetConversationPresentation(ctx, preferenceRequest(&v1.SetConversationPresentationRequest{Id: id, Pinned: proto.Bool(pinned)}, owner))
		if err != nil || result.Msg.GetConversation().GetPinned() != pinned {
			t.Fatalf("set pinned state %t: %v, %v", pinned, result, err)
		}
		changes := receiveStream(t, device).GetChanges()
		if len(changes.GetUpserts()) != 1 || changes.Upserts[0].GetConversation().GetPinned() != pinned {
			t.Fatalf("pinned state %t was not pushed: %v", pinned, changes)
		}
	}

	disconnect()
	if _, err := app.UpdateConversation(ctx, preferenceRequest(&v1.UpdateConversationRequest{Id: id, Title: proto.String("\u79bb\u7ebf\u671f\u95f4\u6539\u540d")}, owner)); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SaveTemporaryConversation(ctx, preferenceRequest(&v1.SaveTemporaryConversationRequest{Id: temporary}, owner)); err != nil {
		t.Fatal(err)
	}
	group, err := app.PutSidebarGroup(ctx, preferenceRequest(&v1.PutSidebarGroupRequest{
		Group: &v1.SidebarGroup{Title: "\u9879\u76ee", FolderEntryId: projectFolderFixture(t, store, "one", "/\u9879\u76ee")},
	}, owner))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.UpdateSidebarSettings(ctx, preferenceRequest(&v1.UpdateSidebarSettingsRequest{Sidebar: &v1.SidebarSettings{Sort: "manual"}}, owner)); err != nil {
		t.Fatal(err)
	}
	background := create(owner, "\u540e\u53f0\u804a\u5929", false)
	backgroundSequence := writeReply(background, "background-turn", "background-reply", "\u79bb\u7ebf\u671f\u95f4\u56de\u590d")
	if _, err := app.UpdateConversation(ctx, preferenceRequest(&v1.UpdateConversationRequest{Id: background, Title: proto.String("\u540e\u53f0\u751f\u6210\u7684\u6807\u9898")}, owner)); err != nil {
		t.Fatal(err)
	}
	device = watch(ctx, second)
	snapshot := receiveStream(t, device).GetSnapshot()
	if len(snapshot.GetEntries()) != 3 || !slices.ContainsFunc(snapshot.Entries, func(entry *v1.ConversationWorkspaceEntry) bool {
		return entry.GetConversation().GetId() == id && entry.GetConversation().GetTitle() == "\u79bb\u7ebf\u671f\u95f4\u6539\u540d" && entry.GetActivity().GetReadSequence() == sequence
	}) || !slices.ContainsFunc(snapshot.Entries, func(entry *v1.ConversationWorkspaceEntry) bool {
		return entry.GetConversation().GetId() == temporary && !entry.GetConversation().GetTemporary()
	}) || len(snapshot.GetSidebar().GetGroups()) != 1 || snapshot.GetSidebarSettings().GetSettings().GetSort() != "manual" {
		t.Fatalf("incomplete reconnect snapshot: %v", snapshot)
	}
	backgroundIndex := slices.IndexFunc(snapshot.Entries, func(entry *v1.ConversationWorkspaceEntry) bool {
		return entry.GetConversation().GetId() == background
	})
	if backgroundIndex < 0 {
		t.Fatalf("missing background conversation from reconnect snapshot: %v", snapshot)
	}
	backgroundEntry := snapshot.Entries[backgroundIndex]
	activity := backgroundEntry.GetActivity()
	if backgroundEntry.GetConversation().GetTitle() != "\u540e\u53f0\u751f\u6210\u7684\u6807\u9898" ||
		activity.GetLatestReplySequence() != backgroundSequence || activity.GetReadSequence() >= backgroundSequence {
		t.Fatalf("background activity after reconnect: %v", backgroundEntry)
	}
	timeline, err := client.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: background}, second))
	if err != nil || len(timeline.Msg.Messages) != 1 || timeline.Msg.Messages[0].Id != "background-reply" ||
		timeline.Msg.Messages[0].Sequence != activity.GetLatestReplySequence() {
		t.Fatalf("timeline and workspace use different reply sequences: %v, %v (%v)", timeline, activity, err)
	}
	marked, err := client.MarkConversationRead(ctx, preferenceRequest(&v1.MarkConversationReadRequest{
		Id: background, ThroughMessageSequence: timeline.Msg.Messages[0].Sequence,
	}, second))
	if err != nil || marked.Msg.ReadSequence != backgroundSequence {
		t.Fatalf("mark background reply after reconnect: %v %v", marked, err)
	}
	if changes := receiveStream(t, device).GetChanges(); len(changes.GetUpserts()) != 1 ||
		changes.Upserts[0].GetActivity().GetId() != background || changes.Upserts[0].GetActivity().GetReadSequence() != backgroundSequence {
		t.Fatalf("background read state was not pushed: %v", changes)
	}
	if _, err := app.DeleteSidebarGroup(ctx, preferenceRequest(&v1.DeleteSidebarGroupRequest{
		Id: group.Msg.Sidebar.Groups[0].Id, Version: group.Msg.Sidebar.Version,
	}, owner)); err != nil {
		t.Fatal(err)
	}
	if changes := receiveStream(t, device).GetChanges(); changes.GetSidebar() == nil || len(changes.Sidebar.Groups) != 0 {
		t.Fatalf("project deletion was not pushed: %v", changes)
	}
	if _, err := app.UpdateSidebarSettings(ctx, preferenceRequest(&v1.UpdateSidebarSettingsRequest{
		Sidebar: &v1.SidebarSettings{Sort: "updated"}, Version: snapshot.SidebarSettings.Version,
	}, owner)); err != nil {
		t.Fatal(err)
	}
	if changes := receiveStream(t, device).GetChanges(); changes.GetSidebarSettings().GetSettings().GetSort() != "updated" {
		t.Fatalf("sidebar settings were not pushed: %v", changes)
	}
	if _, err := app.DeleteConversation(ctx, preferenceRequest(&v1.DeleteConversationRequest{Id: id}, second)); err != nil {
		t.Fatal(err)
	}
	if changes := receiveStream(t, device).GetChanges(); !slices.Equal(changes.GetRemovedIds(), []string{id}) {
		t.Fatalf("conversation deletion was not pushed: %v", changes)
	}
}

func TestTimelineProposesLatestPlainReply(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, store *entstore.Store) {
		fixture, client := testConversationStreams(t, store)
		ctx := t.Context()
		token := fixture.token["one"]
		chat, err := fixture.app.Agents.Create(ctx, "one", "Plan a page", false)
		if err != nil {
			t.Fatal(err)
		}
		const turn, key = "page", "page:answer"
		const body = "# Offline page\n\n- Draw the scene.\n- Verify touch controls."
		if err := store.Run.Create().SetID(turn).SetConversationID(chat.ID).SetKind(run.KindOrdinary).
			SetState(run.StateCompleted).SetPlanMode(true).SetStartedAt(1).SetSequence(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := store.Message.Create().SetKey(key).SetConversationID(chat.ID).SetTurnID(turn).
			SetRole("assistant").SetBody(body).SetCreatedAt(2).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		timeline := func() *v1.GetTimelineResponse {
			t.Helper()
			snapshot, err := client.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID}, token))
			if err != nil {
				t.Fatal(err)
			}
			if len(snapshot.Msg.Messages) != 1 || snapshot.Msg.Messages[0].Text != body {
				t.Fatalf("changed original reply: %v", snapshot.Msg.Messages)
			}
			return snapshot.Msg
		}
		before := timeline()
		if before.PendingPlan != nil || before.Messages[0].Proposal != nil {
			t.Fatal("plain reply automatically created a proposal")
		}
		request := &v1.ControlPlanRequest{Id: chat.ID, PlanId: key, Action: "propose"}
		if _, err := client.ControlPlan(ctx, preferenceRequest(request, fixture.token["two"])); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("cross-account conversion: %v", err)
		}
		response, err := client.ControlPlan(ctx, preferenceRequest(request, token))
		if err != nil || response.Msg.GetPlan().GetState() != "pending" || response.Msg.TurnId != "" {
			t.Fatalf("proposal response = %v, %v", response, err)
		}
		after := timeline()
		if after.Cursor <= before.Cursor || after.GetPendingPlan().GetId() != key || after.Messages[0].GetProposal().GetMarkdown() != body {
			t.Fatalf("missing proposal after refresh: %v", after)
		}
		if _, err := client.ControlPlan(ctx, preferenceRequest(&v1.ControlPlanRequest{Id: chat.ID, PlanId: key, Action: "discard"}, token)); err != nil {
			t.Fatal(err)
		}
		if skipped := timeline(); skipped.PendingPlan != nil || skipped.Messages[0].GetProposal().GetMarkdown() != body {
			t.Fatalf("skipping should only remove the approval controls: %v", skipped)
		}
	})
}

func TestTimelinePlanApprovalKeepsManualQuotes(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, store *entstore.Store) {
		fixture, client := testConversationStreams(t, store)
		ctx, token := t.Context(), fixture.token["one"]
		chat, err := fixture.app.Agents.Create(ctx, "one", "Plan approval", false)
		if err != nil {
			t.Fatal(err)
		}
		const key, body = "proposal", "# Check the delivery"
		if err := store.Message.Create().SetKey(key).SetConversationID(chat.ID).SetTurnID("").SetRole("assistant").
			SetBody(body).SetPlanProposal(true).SetCreatedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := store.ConversationPlan.Create().SetID(key).SetConversationID(chat.ID).SetMarkdown(body).
			SetState("pending").SetCreatedAt(1).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		request := &v1.ApprovePlanRequest{Id: chat.ID, MessageId: key}
		if _, err := client.ApprovePlan(ctx, preferenceRequest(request, token)); err != nil {
			t.Fatal(err)
		}
		const command = "Please implement the plan."
		if _, err := fixture.app.Agents.Send(ctx, "one", chat.ID, command, key, "manual", "user"); err != nil {
			t.Fatal(err)
		}
		snapshot, err := client.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID}, token))
		if err != nil {
			t.Fatal(err)
		}
		messages := snapshot.Msg.Messages
		if snapshot.Msg.PlanMode || snapshot.Msg.GetPlan().GetState() != "running" || len(messages) != 3 ||
			messages[1].Text != command || messages[1].ReplyTo != "" || messages[2].ReplyTo != key {
			t.Fatalf("unexpected approval timeline: %v", snapshot.Msg)
		}
	})
}

func TestConversationTimelineStreamsPlanAndResumes(t *testing.T) {
	forEachServerDatabase(t, checkConversationTimelineStreamsPlanAndResumes)
}

func checkConversationTimelineStreamsPlanAndResumes(t *testing.T, store *entstore.Store) {
	fixture, client := testConversationStreams(t, store)
	app := fixture.app
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	token := fixture.token["one"]
	chat, err := app.Agents.Create(ctx, "one", "\u76ee\u6807\u540c\u6b65", false)
	if err != nil {
		t.Fatal(err)
	}
	watch := func(ctx context.Context, after int64) *connect.ServerStreamForClient[v1.WatchConversationResponse] {
		t.Helper()
		stream, err := client.WatchConversation(ctx, preferenceRequest(&v1.WatchConversationRequest{Id: chat.ID, After: after}, token))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stream.Close() })
		return stream
	}
	liveCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	storePlan := func(key, state, turn string) {
		t.Helper()
		if err := store.ConversationPlan.Create().SetID(key).SetConversationID(chat.ID).SetMarkdown("# Plan").
			SetState(state).SetTurnID(turn).SetCreatedAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	control := func(key, action string) {
		t.Helper()
		if _, err := app.ControlPlan(ctx, preferenceRequest(&v1.ControlPlanRequest{Id: chat.ID, PlanId: key, Action: action}, token)); err != nil {
			t.Fatal(err)
		}
	}
	storePlan("old-plan", "paused", "old-turn")
	storePlan("new-plan", "pending", "")
	initial, err := app.GetTimeline(ctx, preferenceRequest(&v1.GetTimelineRequest{Id: chat.ID}, token))
	if err != nil || initial.Msg.GetPendingPlan().GetId() != "new-plan" || initial.Msg.GetPlan().GetId() != "old-plan" {
		t.Fatalf("timeline did not show both plans: %v", err)
	}
	control("new-plan", "discard")
	live := watch(liveCtx, 0)
	first := receiveStream(t, live).GetEvent()
	if first.GetKind() != "plan.changed" || first.GetSequence() <= 0 {
		t.Fatalf("invalid plan event: %v", first)
	}
	control("old-plan", "resume")
	second := receiveStream(t, live).GetEvent()
	if second.GetKind() != "plan.changed" || second.GetSequence() <= first.Sequence {
		t.Fatalf("plan change was not pushed: %v", second)
	}
	disconnect()
	if _, err := app.SetPlanMode(ctx, preferenceRequest(&v1.SetPlanModeRequest{Id: chat.ID}, token)); err != nil {
		t.Fatal(err)
	}
	resumed := watch(ctx, second.Sequence)
	event := receiveStream(t, resumed).GetEvent()
	if event.GetKind() != "plan.changed" || event.GetSequence() <= second.Sequence {
		t.Fatalf("plan event was not replayed: %v", event)
	}
	if err := app.Auth.DB.Conversation.UpdateOneID(chat.ID).SetStreamFloor(event.Sequence).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if expired := watch(ctx, first.Sequence); expired.Receive() || connect.CodeOf(expired.Err()) != connect.CodeFailedPrecondition {
		t.Fatalf("stale cursor: %v", expired.Err())
	}
}

func TestConversationWorkspaceMultiplexesTimeline(t *testing.T) {
	forEachServerDatabase(t, checkConversationWorkspaceMultiplexesTimeline)
}

func checkConversationWorkspaceMultiplexesTimeline(t *testing.T, store *entstore.Store) {
	fixture, client := testConversationStreams(t, store)
	app := fixture.app
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, resident := range []bool{false, true} {
		chat, err := app.Agents.Create(ctx, "one", "\u65f6\u95f4\u7ebf\u540c\u6b65", resident)
		if err != nil {
			t.Fatal(err)
		}
		watch := func(account string, cursor int64) *connect.ServerStreamForClient[v1.WatchConversationWorkspaceResponse] {
			t.Helper()
			stream, err := client.WatchConversationWorkspace(ctx, preferenceRequest(&v1.WatchConversationWorkspaceRequest{
				ConversationId: chat.ID, TimelineAfter: cursor,
			}, fixture.token[account]))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stream.Close() })
			if receiveStream(t, stream).GetSnapshot() == nil {
				t.Fatal("workspace snapshot was not sent first")
			}
			return stream
		}
		stream := watch("one", 0)
		var sequence int64
		if err := app.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
			row, err := app.Auth.DB.AppendTimeline(ctx, tx, entstore.TimelineEvent{ConversationID: chat.ID, Kind: "message", CreatedAt: 1})
			if err == nil {
				sequence = row.ID
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if event := receiveStream(t, stream).GetTimelineEvent(); event.GetKind() != "message" || event.GetSequence() != sequence {
			t.Fatalf("timeline event was not pushed: %v", event)
		}
		if _, err := app.SetConversationPresentation(ctx, preferenceRequest(&v1.SetConversationPresentationRequest{
			Id: chat.ID, Title: proto.String("\u65f6\u95f4\u7ebf\u4e0e\u5de5\u4f5c\u533a"),
		}, fixture.token["one"])); err != nil {
			t.Fatal(err)
		}
		if changes := receiveStream(t, stream).GetChanges(); len(changes.GetUpserts()) != 1 || changes.Upserts[0].GetConversation().GetTitle() != "\u65f6\u95f4\u7ebf\u4e0e\u5de5\u4f5c\u533a" {
			t.Fatalf("workspace change was not pushed on the same stream: %v", changes)
		}
		_ = stream.Close()
		foreign := watch("two", 0)
		if rejection := receiveStream(t, foreign).GetTimelineError(); rejection.GetCode() != v1.TimelineSubscriptionCode_TIMELINE_SUBSCRIPTION_CODE_NOT_FOUND {
			t.Fatalf("foreign timeline access: %v", rejection)
		}
		_ = foreign.Close()
		if err := app.Auth.DB.Conversation.UpdateOneID(chat.ID).SetStreamFloor(sequence).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		stale := watch("one", 0)
		if rejection := receiveStream(t, stale).GetTimelineError(); rejection.GetCode() != v1.TimelineSubscriptionCode_TIMELINE_SUBSCRIPTION_CODE_CURSOR_EXPIRED {
			t.Fatalf("expired timeline cursor: %v", rejection)
		}
		_ = stale.Close()
	}
}
