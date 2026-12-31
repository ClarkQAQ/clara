package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	v1 "clara/internal/rpc/cloud/v1"
	channel "clara/internal/selected/channels/cloud"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestPageEventsReconnectAndIsolateSubscriptions(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		fixture, client := testConversationStreams(t, db)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		owner := fixture.token["one"]
		watch := func() (*connect.ServerStreamForClient[pageFrame], string, *v1.Preferences) {
			t.Helper()
			stream, err := client.WatchPageEvents(ctx, preferenceRequest(&v1.WatchPageEventsRequest{}, owner))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stream.Close() })
			id := receiveStream(t, stream).GetConnectionId()
			prefs := receiveStream(t, stream).GetChanges().GetPreferences()
			if id == "" || prefs == nil {
				t.Fatal("missing page snapshot")
			}
			return stream, id, prefs
		}
		stream, id, initial := watch()
		set := func(token string, subscriptions ...*v1.PageSubscription) error {
			_, err := client.SetPageSubscriptions(ctx, preferenceRequest(&v1.SetPageSubscriptionsRequest{ConnectionId: id, Subscriptions: subscriptions}, token))
			return err
		}
		workspace := &v1.PageSubscription{Key: "workspace", Source: &v1.PageSubscription_Workspace{Workspace: true}}
		if err := set(fixture.token["two"], workspace); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("foreign connection: %v", err)
		}
		if err := set(owner, workspace, workspace); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("duplicate subscriptions: %v", err)
		}
		if err := set(owner, workspace); err != nil {
			t.Fatal(err)
		}
		if receiveStream(t, stream).GetWorkspace().GetSnapshot() == nil {
			t.Fatal("workspace snapshot missing")
		}
		foreign := &v1.PageSubscription{Key: "bad", Source: &v1.PageSubscription_Timeline{Timeline: &v1.WatchConversationRequest{Id: "missing"}}}
		if err := set(owner, workspace, foreign); err != nil {
			t.Fatal(err)
		}
		if end := receiveStream(t, stream); end.Key != "bad" || end.GetEnd().GetCode() != int32(connect.CodeNotFound) {
			t.Fatalf("subscription failure: %v", end)
		}
		if err := set(owner, workspace); err != nil {
			t.Fatal(err)
		}
		// The Agent and RPC both persist through this service.
		saved, err := fixture.app.Agents.Preferences.Save(ctx, "one", initial.AppearanceVersion, appearanceFixture())
		if err != nil {
			t.Fatal(err)
		}
		if change := receiveStream(t, stream).GetChanges(); !proto.Equal(change.GetPreferences(), saved) {
			t.Fatalf("agent appearance did not arrive: %v", change)
		}
		if err := stream.Close(); err != nil {
			t.Fatal(err)
		}
		next := appearanceFixture()
		next.Shared.ContentSize++
		if _, err := client.UpdateAppearance(ctx, preferenceRequest(&v1.UpdateAppearanceRequest{Version: saved.AppearanceVersion, Appearance: next}, owner)); err != nil {
			t.Fatal(err)
		}
		_, newID, recovered := watch()
		if newID == id || !proto.Equal(recovered.Appearance, next) || recovered.AppearanceVersion != saved.AppearanceVersion+1 {
			t.Fatal("reconnect missed newer settings")
		}
	})
}

func TestPageSeparatesAnswersAndResumesTimeline(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		fixture, client := testConversationStreams(t, db)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		owner := fixture.token["one"]
		stream, err := client.WatchPageEvents(ctx, preferenceRequest(&v1.WatchPageEventsRequest{}, owner))
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		id := receiveStream(t, stream).GetConnectionId()
		receiveStream(t, stream)
		next := func() *pageFrame {
			t.Helper()
			for {
				frame := receiveStream(t, stream)
				if frame.GetChanges() == nil {
					return frame
				}
			}
		}
		for _, resident := range []bool{false, true} {
			chat, err := fixture.app.Agents.Conversations.Create(ctx, "one", "stream", resident)
			if err != nil {
				t.Fatal(err)
			}
			set := func(key string, after int64) {
				sub := &v1.PageSubscription{Key: key, Source: &v1.PageSubscription_Timeline{Timeline: &v1.WatchConversationRequest{Id: chat.ID, After: after}}}
				if _, err := client.SetPageSubscriptions(ctx, preferenceRequest(&v1.SetPageSubscriptionsRequest{ConnectionId: id, Subscriptions: []*v1.PageSubscription{sub}}, owner)); err != nil {
					t.Fatal(err)
				}
			}
			set(chat.ID, 0)
			var sequences []int64
			if err := db.Write(ctx, func(tx *ent.Tx) error {
				for _, kind := range []string{"state", "text.delta", "reasoning.preview", "message"} {
					row, err := db.AppendTimeline(ctx, tx, store.TimelineEvent{ConversationID: chat.ID, TurnID: "turn", Kind: kind, Body: "test", CreatedAt: 1})
					if err != nil {
						return err
					}
					sequences = append(sequences, row.ID)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if e := next().GetTimeline(); e.GetSequence() != sequences[0] {
				t.Fatalf("state: %v", e)
			}
			marker := next()
			if marker.GetAnswerAfter() != sequences[1]-1 {
				t.Fatalf("answer cursor: %v", marker)
			}
			answers, err := client.WatchConversation(ctx, preferenceRequest(&v1.WatchConversationRequest{Id: chat.ID, AnswerOnly: true}, owner))
			if err != nil {
				t.Fatal(err)
			}
			for _, sequence := range sequences[1:3] {
				if e := receiveStream(t, answers).GetEvent(); e.GetSequence() != sequence {
					t.Fatalf("answer: %v", e)
				}
			}
			_ = answers.Close()
			if e := next().GetTimeline(); e.GetSequence() != sequences[3] {
				t.Fatalf("final: %v", e)
			}
			set(chat.ID+"-resume", sequences[2])
			if resumed := next(); resumed.Key != chat.ID+"-resume" || resumed.GetTimeline().GetSequence() != sequences[3] {
				t.Fatalf("replay: %v", resumed)
			}
		}
	})
}

func TestPageChangesOnlyAfterCommit(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		owner := seedServerAccount(t, ctx, db, "page@example.test", false)
		other := db.WatchPageChanges("other")
		defer other.Close()
		page := db.WatchPageChanges(owner.ID)
		defer page.Close()
		quiet := func(p *store.PageChanges) {
			t.Helper()
			select {
			case <-p.Ready():
				t.Fatalf("unexpected changes: %v", p.Take())
			default:
			}
		}
		rollback := errors.New("rollback")
		write := func(failure error) error {
			return db.Write(ctx, func(tx *ent.Tx) error {
				if err := tx.AccountPreference.Create().SetAccountID(owner.ID).Exec(ctx); err != nil {
					return err
				}
				if err := tx.AccountPreference.Update().Where(accountpreference.AccountIDEQ(owner.ID)).SetLocale("en").Exec(ctx); err != nil {
					return err
				}
				db.NotifyPageAfterCommit(tx, owner.ID, "calendar")
				quiet(page)
				return failure
			})
		}
		if err := write(rollback); !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		quiet(page)
		if err := write(nil); err != nil {
			t.Fatal(err)
		}
		quiet(other)
		select {
		case <-page.Ready():
		default:
			t.Fatal("missing commit")
		}
		if got := page.Take(); !slices.Equal(got, []string{"calendar", "preferences"}) {
			t.Fatalf("topics: %v", got)
		}
		quiet(page)
		if err := db.Account.UpdateOneID(owner.ID).SetSpeechVoice("voice").SetDisplayName("Name").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		select {
		case <-page.Ready():
		default:
			t.Fatal("missing account change")
		}
		if got := page.Take(); !slices.Equal(got, []string{"profile", "voice"}) {
			t.Fatalf("compound account change: %v", got)
		}
		quiet(other)
		page.Close()
		db.NotifyPage(owner.ID, "preferences")
		quiet(page)
	})
}

func TestPageAuthorizationSharesWeChatAttempt(t *testing.T) {
	app := testLibrary(t, 0).app
	var checks atomic.Int32
	confirm := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = io.WriteString(w, `{"qrcode":"code","qrcode_img_content":"local"}`)
			return
		}
		if checks.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"status":"scaned"}`)
			return
		}
		select {
		case <-confirm:
			_, _ = io.WriteString(w, `{"status":"confirmed","bot_token":"test","ilink_user_id":"peer"}`)
		case <-r.Context().Done():
		}
	}))
	defer provider.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cfg := app.Auth.Config
	cfg.WeChatAPIBase = provider.URL
	service, err := channel.New(app.Auth.DB, app.Blobs, nil, cfg, app.Log)
	if err != nil {
		t.Fatal(err)
	}
	app.Channels = service
	id, _, err := service.StartWeChat(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	statuses := make(chan string, 4)
	done := make(chan error, 2)
	for range 2 {
		go func() {
			done <- app.endpoints().watchAuthorization(ctx, "one", "wechat", id, func(frame *pageFrame) error {
				statuses <- frame.GetWechat().GetStatus()
				return nil
			})
		}()
		select {
		case status := <-statuses:
			if status != "scaned" {
				t.Fatal(status)
			}
		case err := <-done:
			t.Fatalf("early completion: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(confirm)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if status := <-statuses; status != "confirmed" {
			t.Fatal(status)
		}
	}
	if status, err := service.CheckWeChat(ctx, "one", id, ""); err != nil || status != "confirmed" || checks.Load() != 2 {
		t.Fatalf("reconnect after confirmation: %q, %v, %d checks", status, err, checks.Load())
	}
	if len(app.pageEvents.attempts) != 0 {
		t.Fatal("attempt still registered after both tabs left")
	}
}

func TestPageManagementChanges(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		admin := db.WatchPageChanges("admin")
		admin.SetAdmin(true)
		defer admin.Close()
		other := db.WatchPageChanges("other")
		defer other.Close()
		owner := seedServerAccount(t, ctx, db, "change@example.test", false)
		page := db.WatchPageChanges(owner.ID)
		defer page.Close()
		expect := func(p *store.PageChanges, want ...string) {
			t.Helper()
			if got := p.Take(); !slices.Equal(got, want) {
				t.Fatalf("topics %v, want %v", got, want)
			}
		}
		expect(admin, "admin-accounts")
		changes, stop := db.WatchDeviceTargets()
		defer stop()
		db.Account.UpdateOneID(owner.ID).SetDisabled(true).ExecX(ctx)
		select {
		case <-changes:
		default:
			t.Fatal("account access change did not invalidate device targets")
		}
		expect(admin, "admin-accounts")
		expect(page, "profile")
		db.AuditEntry.Create().SetActorID(owner.ID).SetIdentityID(owner.ID).SetAction("account.login").
			SetTargetID(owner.ID).SetCreatedAt(time.Now().UnixMilli()).ExecX(ctx)
		db.RequestSetting.UpdateOneID(1).SetDays(7).ExecX(ctx)
		expect(admin, "admin-audit", "admin-retention")
		expect(page, "security-history")
		log := db.RequestLog.Create().SetAccountID(owner.ID).SetAlias("test").SetProtocol("agent").
			SetCreatedAt(1).SetState("running").SaveX(ctx)
		expect(page, "usage")
		log.Update().SetState("succeeded").SetFinishedAt(2).ExecX(ctx)
		expect(page, "usage")
		db.RequestLog.DeleteOne(log).ExecX(ctx)
		expect(page, "usage")
		expect(other)
		expect(admin)
		admin.SetAdmin(false)
		db.RequestSetting.UpdateOneID(1).SetDays(9).ExecX(ctx)
		expect(admin)
	})
}
