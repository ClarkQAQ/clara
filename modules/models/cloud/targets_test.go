package relay

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/config"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/observability/cloud"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
	"clara/internal/testutil/postgresfixture"
)

func TestKeyScopedRoutingAndDirectSwitch(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { testKeyScopedRouting(t, "") })
	t.Run("Postgres", func(t *testing.T) { testKeyScopedRouting(t, postgresfixture.DSN(t)) })
}

func testKeyScopedRouting(t *testing.T, dsn string) {
	t.Helper()
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	root, err := store.Initialize(ctx, store.Config{DataRoot: cfg.DataRoot, DatabaseURL: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := testutil.Account(ctx, root, "account", "routing@example.test"); err != nil {
		t.Fatal(err)
	}
	authenticator := auth.Service{DB: root, Config: cfg}
	actor := audit.Actor{Identity: "account"}
	apiKey, _, err := authenticator.RotateKey(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(root, authenticator, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	seen := make(chan string, 16)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		seen <- key
		if key == "first-secret" {
			w.WriteHeader(429)
			return
		}
		_, _ = io.WriteString(w, `{"id":"response","status":"completed","output":[]}`)
	}))
	defer upstream.Close()
	first, second, header := "first-secret", "second-secret", "header-secret"
	channel, err := service.PutChannel(ctx, actor, Channel{
		Name: "keyed", Endpoint: upstream.URL, Enabled: true, Protocols: []string{"responses"}, Models: []string{"upstream"},
		Keys:    []Key{{Name: "First", Enabled: true, Secret: &first}, {Name: "Second", Enabled: true, Secret: &second}},
		Headers: []Header{{Name: "X-Fixture", Value: &header}},
	})
	if err != nil {
		t.Fatal(err)
	}
	value, err := service.PutModel(ctx, actor, Model{ID: "model", APIEnabled: true, Candidates: []Candidate{
		{ChannelID: channel.ID, Model: "upstream"},
		{ChannelID: channel.ID, Model: "upstream", KeyID: channel.Keys[0].ID},
		{ChannelID: channel.ID, Model: "upstream", KeyID: channel.Keys[1].ID},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var channelQueries, modelQueries atomic.Int32
	countQueries := func(count *atomic.Int32) ent.Interceptor {
		return ent.InterceptFunc(func(next ent.Querier) ent.Querier {
			return ent.QuerierFunc(func(ctx context.Context, q ent.Query) (ent.Value, error) {
				count.Add(1)
				return next.Query(ctx, q)
			})
		})
	}
	root.ModelChannel.Intercept(countQueries(&channelQueries))
	root.ManagedModel.Intercept(countQueries(&modelQueries))
	send := func(status int, keys ...string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"model","input":"test"}`))
		req.Header.Set("Authorization", "Bearer "+apiKey)
		result := httptest.NewRecorder()
		service.ServeHTTP(result, req)
		if result.Code != status {
			t.Fatalf("status: %d %s", result.Code, result.Body)
		}
		var hits []string
		for len(seen) > 0 {
			hits = append(hits, <-seen)
		}
		if !slices.Equal(hits, keys) {
			t.Fatalf("attempted %v, want %v", hits, keys)
		}
	}
	send(200, "first-secret", "second-secret")
	send(200, "second-secret")
	if got := channelQueries.Load(); got != 1 {
		t.Fatalf("routing queried the shared channel %d times across two requests and three attempts", got)
	}
	before := modelQueries.Load()
	current, err := service.model(ctx, "reader", value.ID, false)
	if err != nil || current.ActiveKeyID != channel.Keys[1].ID {
		t.Fatalf("sticky key: %q %v", current.ActiveKeyID, err)
	}
	if modelQueries.Load() != before {
		t.Fatal("model lookup missed the warm routing cache")
	}
	if _, err := service.SwitchTarget(ctx, actor, value.ID, 1, channel.Keys[1].ID, current.Revision); !errors.Is(err, ErrUpstreamUnavailable) {
		t.Fatalf("switched to unrelated key: %v", err)
	}
	exact, err := service.SwitchTarget(ctx, actor, value.ID, 1, "", current.Revision)
	if err != nil || exact.ActiveKeyID != channel.Keys[0].ID {
		t.Fatalf("exact target: %+v %v", exact, err)
	}
	send(429, "first-secret")
	if _, err := service.SwitchTarget(ctx, actor, value.ID, 0, channel.Keys[1].ID, current.Revision); !errors.Is(err, ErrRevision) {
		t.Fatalf("accepted stale revision: %v", err)
	}
	if _, err := service.SwitchTarget(ctx, actor, value.ID, 0, channel.Keys[1].ID, exact.Revision); err != nil {
		t.Fatal(err)
	}
	send(200, "second-secret")
	for _, target := range []struct{ key, header, value string }{
		{key: channel.Keys[0].ID, value: first}, {header: "x-fixture", value: header},
	} {
		got, err := service.RevealChannelValue(ctx, actor, channel.ID, target.key, target.header)
		if err != nil || got != target.value {
			t.Fatalf("reveal: %v", err)
		}
	}
	keys, headers, err := service.RevealChannelValues(ctx, actor, channel.ID)
	if err != nil || !maps.Equal(keys, map[string]string{channel.Keys[0].ID: first, channel.Keys[1].ID: second}) ||
		!maps.Equal(headers, map[string]string{"X-Fixture": header}) {
		t.Fatalf("bulk reveal did not return the saved channel credentials: %v", err)
	}
	if keys, headers, err := service.RevealChannelValues(ctx, actor, "missing"); !ent.IsNotFound(err) || keys != nil || headers != nil {
		t.Fatalf("bulk reveal for missing channel: %v", err)
	}
	count := 0
	err = audit.Entries(ctx, root, audit.Filter{Action: "model_channel.value.reveal"}, -1, func(entry audit.Entry) error {
		count++
		if count == 1 {
			var details map[string]int
			if err := json.Unmarshal(entry.Details, &details); err != nil || !maps.Equal(details, map[string]int{"key_count": 2, "header_count": 1}) ||
				entry.Target != channel.ID || entry.Identity != actor.Identity || len(entry.Before)+len(entry.After) != 0 {
				t.Error("bulk reveal audit should only record credential counts")
			}
		}
		if strings.Contains(string(entry.Details), first) || strings.Contains(string(entry.Details), second) || strings.Contains(string(entry.Details), header) {
			t.Error("audit leaked credential")
		}
		return nil
	})
	if err != nil || count != 3 {
		t.Fatalf("audit reveal: %d %v", count, err)
	}
	logs, err := service.logs.Snapshot(ctx, requestlog.Filter{}, 0)
	if err != nil || len(logs.Entries) != 4 || !strings.Contains(string(logs.Entries[0].Attempts), channel.Keys[1].ID) ||
		strings.Contains(string(logs.Entries[0].Attempts), second) {
		t.Fatalf("request did not report key ID safely: %+v %v", logs, err)
	}
	third, err := service.SwitchTarget(ctx, actor, value.ID, 2, "", exact.Revision+1)
	if err != nil || third.Active != 2 {
		t.Fatalf("third target: %+v %v", third, err)
	}
	persisted, err := service.model(ctx, "reader", value.ID, false)
	if err != nil || persisted.Active != third.Active || persisted.ActiveKeyID != third.ActiveKeyID || persisted.Revision != third.Revision {
		t.Fatalf("persisted target: %+v %v", persisted, err)
	}
	priorTargets, err := service.targets(ctx, persisted)
	if err != nil || len(priorTargets) != 1 {
		t.Fatalf("routing snapshot: %d targets, %v", len(priorTargets), err)
	}
	rotated := "rotated-secret"
	channel.Keys[1].Secret = &rotated
	channel, err = service.PutChannel(ctx, actor, channel)
	if err != nil {
		t.Fatal(err)
	}
	dest, err := service.destination(ctx, priorTargets[0].Candidate, "responses")
	if err != nil || dest.upstream.APIKey != rotated {
		t.Fatal("an in-flight request continued using a rotated credential")
	}
	send(200, rotated)
	channel.Enabled = false
	channel, err = service.PutChannel(ctx, actor, channel)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.destination(ctx, priorTargets[0].Candidate, "responses"); !errors.Is(err, ErrRoute) {
		t.Fatalf("an in-flight request used a disabled channel: %v", err)
	}
	send(503)
	if err := root.ManagedModel.Create().SetID("preexisting").SetActive(true).SetConfig(`{"ID":"preexisting","APIEnabled":true}`).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	preexisting, err := service.model(ctx, "reader", "preexisting", false)
	if err != nil || preexisting.Active != 1 {
		t.Fatalf("existing Ent active target: %+v %v", preexisting, err)
	}
	sticky, err := service.PutModel(ctx, actor, Model{ID: "sticky", APIEnabled: true,
		Candidates: value.Candidates[:1], ActiveKeyID: channel.Keys[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	channel.Enabled = true
	channel.Keys = channel.Keys[1:]
	if _, err := service.PutChannel(ctx, actor, channel); err != nil {
		t.Fatal(err)
	}
	current, err = service.cachedModel(ctx, value.ID)
	if err != nil || !slices.Equal(current.Candidates, []Candidate{value.Candidates[0], value.Candidates[2]}) ||
		current.Active != 1 || current.ActiveKeyID != third.ActiveKeyID || current.Revision != third.Revision+1 {
		t.Fatalf("removing a pinned key changed the surviving target: %+v %v", current, err)
	}
	current, err = service.cachedModel(ctx, sticky.ID)
	if err != nil || !slices.Equal(current.Candidates, sticky.Candidates) || current.ActiveKeyID != "" || current.Revision != sticky.Revision+1 {
		t.Fatalf("all-keys candidate retained the removed active key: %+v %v", current, err)
	}
	send(200, rotated)
}

func TestSelectModelReadsItsTransaction(t *testing.T) {
	ctx := t.Context()
	store, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service, err := New(store, auth.Service{DB: store}, config.Env{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = store.Write(ctx, func(tx *ent.Tx) error {
		if err := tx.ManagedModel.Create().SetID("candidate").
			SetConfig(`{"ID":"candidate","InternalEnabled":true,"Efforts":["low"]}`).Exec(ctx); err != nil {
			return err
		}
		selected, err := service.SelectModel(ctx, tx, "reader", "", "low")
		if selected != "candidate" || err != nil {
			t.Errorf("selected %q from the transaction: %v", selected, err)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
