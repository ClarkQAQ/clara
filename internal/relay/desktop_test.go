package relay

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/auth"
	"clara/internal/config"
	"clara/internal/requestlog"
	"clara/internal/testutil"
	"clara/pkg/model"
	"clara/pkg/model/provider"
)

func TestDesktopResponsesUsesAgentCatalog(t *testing.T) {
	ctx := t.Context()
	cfg := config.Env{DataRoot: t.TempDir(), SessionTTL: time.Hour, SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := testutil.Account(ctx, database, "desktop", "relay-desktop@test.local"); err != nil {
		t.Fatal(err)
	}
	authentication := auth.Service{DB: database, Config: cfg}
	service, err := New(database, authentication, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	browser, err := authentication.Issue(ctx, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	const redirect = "http://127.0.0.1:32123/oauth/callback"
	const verifier = "desktop-model-verifier-0123456789-0123456789"
	verifierHash := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(verifierHash[:])
	code, err := authentication.AuthorizeDesktop(ctx, "Bearer "+browser, redirect, challenge)
	if err != nil {
		t.Fatal(err)
	}
	desktop, err := authentication.ExchangeDesktopCode(ctx, redirect, code, verifier)
	if err != nil {
		t.Fatal(err)
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("desktop session forwarded to the upstream")
		}
		writeResponsesFixture(w, "managed reply")
	}))
	defer upstream.Close()
	channel, err := service.PutChannel(ctx, audit.Actor{}, Channel{
		Name: "test", Endpoint: upstream.URL, Enabled: true, Protocols: []string{"responses"}, Models: []string{"upstream"},
	})
	if err != nil {
		t.Fatal(err)
	}
	candidates := []Candidate{{ChannelID: channel.ID, Model: "upstream"}}
	for _, model := range []Model{
		{ID: "agent-only", InternalEnabled: true, Candidates: candidates},
		{ID: "api-only", APIEnabled: true, Candidates: candidates},
	} {
		if _, err := service.PutModel(ctx, audit.Actor{}, model); err != nil {
			t.Fatal(err)
		}
	}
	post := func(token, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		out := httptest.NewRecorder()
		service.DesktopResponses(out, r)
		return out
	}
	const body = `{"model":"agent-only","input":"private workspace prompt","stream":true}`
	if out := post(browser, "/v1/responses", body); out.Code != http.StatusUnauthorized {
		t.Fatalf("browser token got response %d %s", out.Code, out.Body.String())
	}
	if out := post(desktop, "/v1/responses", body); out.Code != http.StatusOK || !strings.Contains(out.Body.String(), "managed reply") {
		t.Fatalf("agent model got response %d %s", out.Code, out.Body.String())
	}
	entry := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Alias == "agent-only" })
	if entry.Account != "desktop" || entry.Protocol != "agent" || entry.State != "succeeded" || len(entry.Usage) == 0 {
		t.Fatalf("unexpected request log: %+v", entry)
	}
	assertRequestBody(t, service.logs, entry.Sequence, "input", requestlog.StateOmitted, "")
	assertRequestBody(t, service.logs, entry.Sequence, "output", requestlog.StateOmitted, "")
	if out := post(desktop, "/v1/responses", strings.Replace(body, "agent-only", "api-only", 1)); out.Code != http.StatusNotFound {
		t.Fatalf("public-only model returned %d %s", out.Code, out.Body.String())
	}

	service.ModelDemo = true
	site := httptest.NewServer(http.HandlerFunc(service.DesktopResponses))
	defer site.Close()
	api, err := provider.New(provider.WithBaseURL(site.URL+"/v1"), provider.WithAPI(provider.APIResponses), provider.WithAPIKey(desktop))
	if err != nil {
		t.Fatal(err)
	}
	demo, err := api.LanguageModel(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	stream, err := demo.Stream(ctx, model.Call{Prompt: []model.Message{model.NewUserMessage("stream hello")}})
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	var finished bool
	for part := range stream {
		switch part.Type {
		case model.StreamPartTypeTextDelta:
			text.WriteString(part.Delta)
		case model.StreamPartTypeFinish:
			finished = true
		case model.StreamPartTypeError:
			t.Fatal(part.Error)
		}
	}
	if text.String() != "Demo reply: stream hello" || !finished {
		t.Fatalf("demo text = %q, finished = %t", text.String(), finished)
	}
	if out := post(desktop, "/v1/responses/compact", `{"model":"demo","input":"compact"}`); out.Code != http.StatusOK || !strings.Contains(out.Body.String(), `"object":"response.compaction"`) {
		t.Fatalf("demo compact returned %d %s", out.Code, out.Body.String())
	}
}
