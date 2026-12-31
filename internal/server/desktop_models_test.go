package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/apperror"
	v1 "clara/internal/rpc/cloud/v1"
	auth "clara/internal/selected/account/cloud"
	audit "clara/internal/selected/audit/cloud"
	billing "clara/internal/selected/billing/cloud"
	relay "clara/internal/selected/models/cloud"
	"clara/internal/selected/models/cloud/api"
	requestlog "clara/internal/selected/observability/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/appwire"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func desktopModelLogin(t *testing.T, app *Server, browser string) string {
	t.Helper()
	const redirect = "http://127.0.0.1:49701/oauth/callback"
	code, err := app.Auth.AuthorizeDesktop(t.Context(), "Bearer "+browser, redirect, "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM")
	if err != nil {
		t.Fatal(err)
	}
	token, err := app.Auth.ExchangeDesktopCode(t.Context(), redirect, code, "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk",
		auth.SessionClient{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", DeviceName: "Laptop", Platform: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func desktopModelRequest(t *testing.T, handler http.Handler, token, path, body string, status int, code string) string {
	t.Helper()
	method := http.MethodPost
	if path == "models" {
		method = http.MethodGet
	}
	r := httptest.NewRequestWithContext(t.Context(), method, "/api/desktop/"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != status || w.Header().Get(apperror.HTTPCodeHeader) != code {
		t.Fatalf("%s: %d %s %s, want %d %s", path, w.Code, w.Header().Get(apperror.HTTPCodeHeader), w.Body, status, code)
	}
	if code != "" && code != "login_required" && !strings.Contains(w.Body.String(), `"code":"`+code+`"`) {
		t.Fatalf("missing error code %s: %s", code, w.Body)
	}
	return w.Body.String()
}

func TestDesktopModelCatalogAndBilling(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		ctx := t.Context()
		app, handler := setupBackupServer(t, db, 1)
		account, browser := registerBackupAccount(t, app, "clara@models.test")
		token := desktopModelLogin(t, app, browser)
		const alias = "team/alias.v1:high"
		const upstreamID = "deepseek-private-upstream"
		const body = `{"model":"` + alias + `","input":"hello","reasoning":{"effort":"high"},"max_output_tokens":4000}`
		catalog := func() appwire.CloudCatalog {
			t.Helper()
			raw := desktopModelRequest(t, handler, token, "models", "", 200, "")
			var result appwire.CloudCatalog
			if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Models == nil || strings.Contains(raw, "private-upstream") {
				t.Fatalf("catalog = %s, %v", raw, err)
			}
			web, err := app.endpoints().ListModels(ctx, preferenceRequest(&v1.ListModelsRequest{}, browser))
			if err != nil || web.Msg.DefaultAlias != result.DefaultAlias || len(web.Msg.Models) != len(result.Models) {
				t.Fatalf("WebUI catalog = %v %v, desktop = %+v", web, err, result)
			}
			return result
		}
		send := func(payload string, status int, code string) string {
			t.Helper()
			return desktopModelRequest(t, handler, token, "responses", payload, status, code)
		}
		if got := catalog(); got.DefaultAlias != "" || len(got.Models) != 0 {
			t.Fatalf("empty catalog = %+v", got)
		}
		desktopModelRequest(t, handler, browser, "models", "", 401, "login_required")
		desktopModelRequest(t, handler, browser, "responses", body, 401, "login_required")
		for _, path := range []string{"models/v1/responses", "responses/compact", "chat/completions"} {
			desktopModelRequest(t, handler, token, path, body, 404, "")
		}
		var calls atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			var req struct {
				Model     string
				Reasoning struct{ Effort string }
				MaxOutput int `json:"max_output_tokens"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.URL.Path != "/v1/responses" || req.Model != upstreamID ||
				req.Reasoning.Effort != "high" || req.MaxOutput != 1024 || r.Header.Get("Authorization") != "" {
				t.Errorf("unexpected upstream request %s %+v, %v", r.URL.Path, req, err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"response","status":"completed","model":"`+upstreamID+`","output":[],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`)
		}))
		defer upstream.Close()
		actor := audit.Actor{Identity: account.ID}
		channel, err := app.Relay.PutChannel(ctx, actor, relay.Channel{Name: "private-upstream", Endpoint: upstream.URL, Enabled: true,
			Protocols: []string{"responses"}, Models: []string{upstreamID}})
		if err != nil {
			t.Fatal(err)
		}
		save := func(m relay.Model) relay.Model {
			t.Helper()
			m.Candidates = []relay.Candidate{{ChannelID: channel.ID, Model: upstreamID}}
			saved, err := app.Relay.PutModel(ctx, actor, m)
			if err != nil {
				t.Fatal(err)
			}
			return saved
		}
		save(relay.Model{ID: "api-only", APIEnabled: true})
		save(relay.Model{ID: "plus", InternalEnabled: true, SubscriptionOnly: true})
		managed := relay.Model{ID: alias, DisplayName: "Team", InternalEnabled: true, ContextWindow: 65536, MaxOutput: 1024,
			AllRequestsPrompt: "Shared\npreferences", AgentPrompt: "Agent instructions",
			Modalities: []string{"text"}, ReasoningLevels: []relay.ReasoningLevel{{Level: "none"}, {Level: "high", DisplayName: "Deep"}},
			Price: &relay.Price{Input: "1", Output: "2"}}
		if err := json.Unmarshal([]byte(`{"reserve_tokens":4096,"background_tokens":0,"image_output_pixels":5000000,"input_images":9,"image_edge":4096}`), &managed.Limits); err != nil {
			t.Fatal(err)
		}
		managed = save(managed)
		limits := app.Auth.Settings.Limits()
		want := appwire.CloudModel{Limits: &appwire.CloudModelLimits{
			ModelRequestBytes: limits.ModelRequestBytes, ImageBytes: limits.ImageBytes, ImagePixels: int64(limits.ImagePixels),
			InputImages: 9, ImageOutputPixels: 5000000, ImageEdge: 4096,
		}, Alias: alias, DisplayName: "Team", ReplayReasoning: true, ContextWindow: 65536, MaxOutputTokens: 1024,
			AllRequestsPrompt: managed.AllRequestsPrompt, AgentPrompt: managed.AgentPrompt,
			Compaction: &appwire.CloudCompaction{ReserveTokens: 4096, BackgroundTokens: 0, KeepRecentTokens: 20000},
			Modalities: []string{"text"}, ReasoningLevels: []appwire.ReasoningLevel{{Level: "none"}, {Level: "high", DisplayName: "Deep"}}}
		if got := catalog(); got.DefaultAlias != alias || !reflect.DeepEqual(got.Models, []appwire.CloudModel{want}) {
			t.Fatalf("catalog = %+v", got)
		}
		edit := modelsapi.AsManaged(managed, "CNY", map[string]relay.Channel{channel.ID: channel})
		edit.AllRequestsPrompt = "Updated instructions"
		edit.AgentPrompt = ""
		updated, err := app.endpoints().PutManagedModel(ctx, preferenceRequest(&v1.PutManagedModelRequest{Model: edit}, browser))
		if err != nil {
			t.Fatal(err)
		}
		managed.Revision = updated.Msg.Model.Revision
		managed.AllRequestsPrompt, managed.AgentPrompt = edit.AllRequestsPrompt, edit.AgentPrompt
		if got := catalog(); len(got.Models) != 1 || got.Models[0].AllRequestsPrompt != edit.AllRequestsPrompt || got.Models[0].AgentPrompt != "" {
			t.Fatalf("model prompts not refreshed: %+v", got)
		}
		send(`{"model":"api-only"}`, 404, "model_not_found")
		send(`{"model":"plus"}`, 404, "model_not_found")
		send(strings.Replace(body, `"high"`, `"medium"`, 1), 400, "unsupported_reasoning_effort")
		for _, media := range []string{
			`[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]`,
			`[{"type":"function_call_output","output":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]`,
		} {
			send(strings.Replace(body, `"hello"`, media, 1), 400, "unsupported_modality")
		}
		send(body, 402, "insufficient_credit")
		wallet := billing.Service{DB: db, Currency: "CNY"}
		if _, err := wallet.UpdateAccount(ctx, actor, account.ID, billing.AccountUpdate{IdempotencyKey: "fixture-balance", BalanceDelta: "1"}); err != nil {
			t.Fatal(err)
		}
		if got := send(body, 200, ""); !strings.Contains(got, `"model":"`+alias+`"`) || strings.Contains(got, "private-upstream") {
			t.Fatalf("unexpected response %s", got)
		}
		logs, err := requestlog.New(db).Snapshot(ctx, requestlog.Filter{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		var charged int
		for _, entry := range logs.Entries {
			if entry.BalanceAmount != nil {
				charged++
				if entry.Account != account.ID || entry.Protocol != "agent" || entry.Alias != alias || *entry.BalanceAmount != "0.000008" {
					t.Fatalf("unexpected charge %+v", entry)
				}
			}
		}
		if charged != 1 {
			t.Fatalf("expected one charge, got %d", charged)
		}
		if _, err := wallet.SaveCatalog(ctx, actor, 0, billing.Settings{Tiers: []billing.Tier{{ID: "restricted", Name: "Restricted", Unlimited: true, NoExpiration: true, Rights: billing.Rights{ModelIDs: []string{"plus"}}}}}); err != nil {
			t.Fatal(err)
		}
		sub, err := db.BillingSubscription.Create().SetAccountID(account.ID).SetTierID("restricted").SetTierName("Restricted").
			SetStartsAt(1).SetEndsAt(0).SetDefaultDurationMs(0).SetUnlimited(true).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		send(body, 404, "model_not_found")
		if got := catalog(); got.DefaultAlias != "plus" || len(got.Models) != 1 || got.Models[0].ReasoningLevels == nil || len(got.Models[0].ReasoningLevels) != 0 {
			t.Fatalf("restricted catalog = %+v", got)
		}
		if err := db.BillingSubscription.UpdateOneID(sub.ID).SetEndsAt(time.Now().UnixMilli()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		send(`{"model":"plus"}`, 404, "model_not_found")
		managed.ReasoningLevels, managed.Efforts = nil, nil
		managed = save(managed)
		send(body, 400, "unsupported_reasoning_effort")
		managed.InternalEnabled = false
		save(managed)
		send(body, 404, "model_not_found")
		if got := catalog(); len(got.Models) != 0 || calls.Load() != 1 {
			t.Fatalf("unexpected upstream calls %d or catalog %+v", calls.Load(), got)
		}
	})
}

func TestDesktopModelLogoutDisconnectsDevice(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, db *store.Store) {
		app, handler := setupBackupServer(t, db, 1)
		app.Relay.ModelDemo = true
		_, browser := registerBackupAccount(t, app, "code@logout.test")
		token := desktopModelLogin(t, app, browser)
		const body = `{"model":"demo","input":"hello","stream":true}`
		if stream := desktopModelRequest(t, handler, token, "responses", body, 200, ""); !strings.Contains(stream, "response.completed") || !strings.Contains(stream, "Demo reply") {
			t.Fatalf("demo response %s", stream)
		}
		site := httptest.NewServer(handler)
		defer site.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		//nolint:bodyclose // websocket.Dial owns the handshake body, including on failure.
		conn, _, err := websocket.Dial(ctx, site.URL+"/api/desktop/connect?version=2", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		if err := wsjson.Write(ctx, conn, appwire.DesktopHello{Home: "/tmp", Shell: "sh"}); err != nil {
			t.Fatal(err)
		}
		var state appwire.DesktopRequest
		if err := wsjson.Read(ctx, conn, &state); err != nil || state.Method != "state" || !state.Enabled {
			t.Fatalf("initial state = %+v %v", state, err)
		}
		closed := conn.CloseRead(ctx)
		desktopModelRequest(t, handler, token, "logout", "", 204, "")
		<-closed.Done()
		if ctx.Err() != nil {
			t.Fatal("logout did not close the connection")
		}
		desktopModelRequest(t, handler, token, "models", "", 401, "login_required")
		desktopModelRequest(t, handler, token, "responses", body, 401, "login_required")
	})
}
