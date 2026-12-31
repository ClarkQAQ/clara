package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"sync/atomic"
	"testing"

	ent "clara/ent/cloud"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	agent "clara/internal/selected/agent/cloud"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/api"
	store "clara/internal/store/cloud"
	"clara/internal/testutil/billingfixture"
	"google.golang.org/protobuf/proto"
)

func TestTimelineCallbackQueries(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		billingfixture.Enable(t, db, 0)
		accounts := auth.Service{DB: db}
		owner := seedServerAccount(t, ctx, db, "callbacks@resident.test", false)
		other := seedServerAccount(t, ctx, db, "other@resident.test", false)
		token, err := accounts.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		agents := agent.New(db, nil, nil, nil, 1, slog.Default())
		app := Server{Context: Context{Auth: accounts, Agents: agents.Services, Log: slog.Default()}}
		clara, err := agents.Conversations.Ensure(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		foreign, err := agents.Conversations.Create(ctx, other.ID, "foreign", false)
		if err != nil {
			t.Fatal(err)
		}
		target, err := agents.Conversations.Create(ctx, owner.ID, "target", false)
		if err != nil {
			t.Fatal(err)
		}
		var count atomic.Int32
		db.Conversation.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
			return ent.QuerierFunc(func(ctx context.Context, q ent.Query) (ent.Value, error) {
				count.Add(1)
				return next.Query(ctx, q)
			})
		}))
		read := func(before int64) (*v1.GetClaraTimelineResponse, int32) {
			t.Helper()
			count.Store(0)
			response, err := app.endpoints().GetClaraTimeline(ctx, preferenceRequest(&v1.GetClaraTimelineRequest{Id: clara.ID, Before: before}, token))
			if err != nil {
				t.Fatal(err)
			}
			return response.Msg, count.Load()
		}
		_, base := read(0)
		ordinary := &v1.GetTimelineRequest{Id: target.ID}
		count.Store(0)
		if _, err := app.endpoints().ReadTimeline(ctx, owner.ID, ordinary, nil); err != nil {
			t.Fatal(err)
		}
		ordinaryBase := count.Load()
		for i, body := range []string{"", "invalid", "{}"} {
			db.Message.Create().SetKey("invalid-" + strconv.Itoa(i)).SetConversationID(target.ID).
				SetTurnID("").SetRole("callback").SetBody("").SetCallback(body).SetCreatedAt(1).ExecX(ctx)
		}
		count.Store(0)
		empty, err := app.endpoints().ReadTimeline(ctx, owner.ID, ordinary, nil)
		if err != nil || count.Load() != ordinaryBase || len(empty.Messages) != 3 || !empty.Messages[2].GetCallback().GetTargetDeleted() {
			t.Fatalf("invalid targets: got %d extra queries, %v, %v", count.Load()-ordinaryBase, empty, err)
		}
		targets := []string{target.ID, foreign.ID, "deleted"}
		for i := 0; i <= chatapi.TimelinePageSize; i++ {
			data, err := json.Marshal(chats.DelegationEvent{ConversationID: targets[i%len(targets)]})
			if err != nil {
				t.Fatal(err)
			}
			db.Message.Create().SetKey("callback-" + strconv.Itoa(i)).SetConversationID(clara.ID).SetTurnID("").SetRole("callback").SetBody("").SetCallback(string(data)).SetCreatedAt(1).ExecX(ctx)
			if i == 0 {
				if _, n := read(0); n != base+1 {
					t.Fatalf("single callback queries = %d", n-base)
				}
			}
		}
		page, n := read(0)
		if n != base+1 || len(page.Messages) != chatapi.TimelinePageSize || !page.HasOlder {
			t.Fatalf("full page: %d callback queries, %d messages, has older %t", n-base, len(page.Messages), page.HasOlder)
		}
		for i, m := range page.Messages {
			id := targets[(i+1)%len(targets)]
			if m.Callback == nil || m.Callback.ConversationId != id || m.Callback.TargetDeleted != (id != target.ID) {
				t.Fatalf("callback %d = %v", i, m.Callback)
			}
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := app.endpoints().ReadTimeline(canceled, owner.ID, &v1.GetTimelineRequest{Id: clara.ID}, &chatapi.ClaraTimeline{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled timeline: %v", err)
		}
		reconnected, n := read(0)
		if n != base+1 || !proto.Equal(page, reconnected) {
			t.Fatalf("reconnected page changed, callback queries = %d", n-base)
		}
		older, _ := read(page.Messages[0].Sequence)
		if len(older.Messages) != 1 || older.Messages[0].Id != "callback-0" || older.HasOlder {
			t.Fatalf("older page: %v", older)
		}
	})
}
