package relay

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"clara-cloud/internal/audit"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/requestlog"
)

func TestKeyScopedRoutingAndDirectSwitch(t *testing.T) {
	ctx := context.Background()
	cfg := config.Env{DataRoot: t.TempDir(), SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	root, err := db.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := root.ExecContext(ctx, "INSERT INTO accounts(id,email,password_hash,created_at) VALUES('account','routing@example.test','',0)"); err != nil {
		t.Fatal(err)
	}
	authenticator := auth.Service{DB: root}
	actor := audit.Actor{Identity: "account"}
	apiKey, _, err := authenticator.RotateKey(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(root, authenticator, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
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
	}})
	if err != nil {
		t.Fatal(err)
	}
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
	current, err := service.model(ctx, value.ID, false)
	if err != nil || current.ActiveKeyID != channel.Keys[1].ID {
		t.Fatalf("sticky key: %q %v", current.ActiveKeyID, err)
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
	count := 0
	err = audit.Entries(ctx, root, audit.Filter{Action: "model_channel.value.reveal"}, -1, func(entry audit.Entry) error {
		count++
		if strings.Contains(string(entry.Details), first) || strings.Contains(string(entry.Details), header) {
			t.Error("audit leaked credential")
		}
		return nil
	})
	if err != nil || count != 2 {
		t.Fatalf("audit reveal: %d %v", count, err)
	}
	logs, err := service.logs.Snapshot(ctx, requestlog.Filter{}, 0)
	if err != nil || len(logs.Entries) != 4 || !strings.Contains(string(logs.Entries[0].Attempts), channel.Keys[1].ID) ||
		strings.Contains(string(logs.Entries[0].Attempts), second) {
		t.Fatalf("request did not report key ID safely: %+v %v", logs, err)
	}
	channel.Keys = channel.Keys[1:]
	if _, err := service.PutChannel(ctx, actor, channel); !errors.Is(err, ErrReferenced) {
		t.Fatalf("removed a referenced key: %v", err)
	}
}
