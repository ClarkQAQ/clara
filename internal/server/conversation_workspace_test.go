package server

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/config"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"clara-cloud/internal/rpc/clara/v1/clarav1connect"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func testConversationStreams(t *testing.T) (libraryFixture, clarav1connect.CloudServiceClient) {
	t.Helper()
	fixture := testLibrary(t, 0)
	app := fixture.app
	app.Agents = agent.New(app.Auth.DB, app.Blobs, nil, agent.Demo{}, 1, slog.Default())
	http := httptest.NewServer(app.Handler(config.Env{}))
	t.Cleanup(http.Close)
	return fixture, clarav1connect.NewCloudServiceClient(http.Client(), http.URL+"/rpc")
}

func receiveStream[T any](t *testing.T, stream *connect.ServerStreamForClient[T]) *T {
	t.Helper()
	if !stream.Receive() {
		t.Fatalf("stream ended: %v", stream.Err())
	}
	return stream.Msg()
}

func TestConversationWorkspaceStreamsChangesAndRecovers(t *testing.T) {
	fixture, client := testConversationStreams(t)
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
	foreign := create(other, "其他账号", false)
	temporary := create(owner, "临时聊天", true)
	id := create(second, "跨设备", false)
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

	var sequence int64
	err = app.Agents.DB.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO runs(id,conversation_id,state,started_at,plan_mode) VALUES('sync-turn',?,'completed',1,0)`, id); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `INSERT INTO messages(id,conversation_id,turn_id,role,body,created_at)
			VALUES('sync-reply',?,'sync-turn','assistant','新回复',1) RETURNING sequence`, id).Scan(&sequence)
	})
	if err != nil {
		t.Fatal(err)
	}
	if changes := receiveStream(t, device).GetChanges(); len(changes.GetUpserts()) != 1 || changes.Upserts[0].GetActivity().GetPreview() != "新回复" {
		t.Fatalf("reply was not pushed: %v", changes)
	}
	if _, err := app.MarkConversationRead(ctx, preferenceRequest(&v1.MarkConversationReadRequest{Id: id, ThroughMessageSequence: sequence}, owner)); err != nil {
		t.Fatal(err)
	}
	if changes := receiveStream(t, device).GetChanges(); len(changes.GetUpserts()) != 1 || changes.Upserts[0].GetActivity().GetReadSequence() != sequence {
		t.Fatalf("read state was not pushed: %v", changes)
	}

	disconnect()
	if _, err := app.UpdateConversation(ctx, preferenceRequest(&v1.UpdateConversationRequest{Id: id, Title: proto.String("离线期间改名")}, owner)); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SaveTemporaryConversation(ctx, preferenceRequest(&v1.SaveTemporaryConversationRequest{Id: temporary}, owner)); err != nil {
		t.Fatal(err)
	}
	group, err := app.PutSidebarGroup(ctx, preferenceRequest(&v1.PutSidebarGroupRequest{Group: &v1.SidebarGroup{Title: "项目"}}, owner))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.UpdateSidebarSettings(ctx, preferenceRequest(&v1.UpdateSidebarSettingsRequest{Sidebar: &v1.SidebarSettings{Sort: "manual"}}, owner)); err != nil {
		t.Fatal(err)
	}
	device = watch(ctx, second)
	snapshot := receiveStream(t, device).GetSnapshot()
	if len(snapshot.GetEntries()) != 2 || !slices.ContainsFunc(snapshot.Entries, func(entry *v1.ConversationWorkspaceEntry) bool {
		return entry.GetConversation().GetId() == id && entry.GetConversation().GetTitle() == "离线期间改名" && entry.GetActivity().GetReadSequence() == sequence
	}) || !slices.ContainsFunc(snapshot.Entries, func(entry *v1.ConversationWorkspaceEntry) bool {
		return entry.GetConversation().GetId() == temporary && !entry.GetConversation().GetTemporary()
	}) || len(snapshot.GetSidebar().GetGroups()) != 1 || snapshot.GetSidebarSettings().GetSettings().GetSort() != "manual" {
		t.Fatalf("incomplete reconnect snapshot: %v", snapshot)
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

func TestConversationTimelineStreamsGoalAndResumes(t *testing.T) {
	fixture, client := testConversationStreams(t)
	app := fixture.app
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	token := fixture.token["one"]
	chat, err := app.Agents.Create(ctx, "one", "目标同步", false)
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
	setGoal := func(action string) {
		t.Helper()
		if _, err := app.SetGoal(ctx, preferenceRequest(&v1.SetGoalRequest{Id: chat.ID, Action: action, Objective: "跨端目标"}, token)); err != nil {
			t.Fatal(err)
		}
	}
	setGoal("start")
	live := watch(liveCtx, 0)
	first := receiveStream(t, live).GetEvent()
	if first.GetKind() != "goal.changed" || first.GetSequence() <= 0 {
		t.Fatalf("invalid goal event: %v", first)
	}
	setGoal("pause")
	second := receiveStream(t, live).GetEvent()
	if second.GetKind() != "goal.changed" || second.GetSequence() <= first.Sequence {
		t.Fatalf("goal change was not pushed: %v", second)
	}
	disconnect()
	setGoal("resume")
	resumed := watch(ctx, second.Sequence)
	event := receiveStream(t, resumed).GetEvent()
	if event.GetKind() != "goal.changed" || event.GetSequence() <= second.Sequence {
		t.Fatalf("goal event was not replayed: %v", event)
	}
	if _, err := app.Agents.DB.ExecContext(ctx, "UPDATE conversations SET stream_floor=? WHERE id=?", event.Sequence, chat.ID); err != nil {
		t.Fatal(err)
	}
	if expired := watch(ctx, first.Sequence); expired.Receive() || connect.CodeOf(expired.Err()) != connect.CodeFailedPrecondition {
		t.Fatalf("stale cursor: %v", expired.Err())
	}
}

func TestConversationWorkspaceMultiplexesTimeline(t *testing.T) {
	fixture, client := testConversationStreams(t)
	app := fixture.app
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, resident := range []bool{false, true} {
		chat, err := app.Agents.Create(ctx, "one", "时间线同步", resident)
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
		if err := app.Agents.DB.QueryRowContext(ctx, `INSERT INTO events(conversation_id,turn_id,kind,body,created_at)
			VALUES(?,'','message','',1) RETURNING sequence`, chat.ID).Scan(&sequence); err != nil {
			t.Fatal(err)
		}
		if event := receiveStream(t, stream).GetTimelineEvent(); event.GetKind() != "message" || event.GetSequence() != sequence {
			t.Fatalf("timeline event was not pushed: %v", event)
		}
		if _, err := app.SetConversationPresentation(ctx, preferenceRequest(&v1.SetConversationPresentationRequest{
			Id: chat.ID, Title: proto.String("时间线与工作区"),
		}, fixture.token["one"])); err != nil {
			t.Fatal(err)
		}
		if changes := receiveStream(t, stream).GetChanges(); len(changes.GetUpserts()) != 1 || changes.Upserts[0].GetConversation().GetTitle() != "时间线与工作区" {
			t.Fatalf("workspace change was not pushed on the same stream: %v", changes)
		}
		_ = stream.Close()
		foreign := watch("two", 0)
		if rejection := receiveStream(t, foreign).GetTimelineError(); rejection.GetCode() != v1.TimelineSubscriptionCode_TIMELINE_SUBSCRIPTION_CODE_NOT_FOUND {
			t.Fatalf("foreign timeline access: %v", rejection)
		}
		_ = foreign.Close()
		if _, err := app.Agents.DB.ExecContext(ctx, "UPDATE conversations SET stream_floor=? WHERE id=?", sequence, chat.ID); err != nil {
			t.Fatal(err)
		}
		stale := watch("one", 0)
		if rejection := receiveStream(t, stale).GetTimelineError(); rejection.GetCode() != v1.TimelineSubscriptionCode_TIMELINE_SUBSCRIPTION_CODE_CURSOR_EXPIRED {
			t.Fatalf("expired timeline cursor: %v", rejection)
		}
		_ = stale.Close()
	}
}
