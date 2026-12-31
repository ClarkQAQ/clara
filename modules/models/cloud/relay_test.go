package relay

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/config"
	"clara/internal/logging"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil"
	"clara/pkg/model"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestUpstreamTimeoutInheritance(t *testing.T) {
	const short = 40 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	service, _ := newTitleRelayTest(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		for range 2 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(3 * short):
				w.(http.Flusher).Flush()
			}
		}
		_, _ = io.WriteString(w, `{"id":"resp_ok","object":"response","status":"completed","output":[]}`)
	})
	setRelayTimeouts(t, service, short, short)
	value, err := service.cachedModel(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	override := func(header, idle time.Duration) {
		t.Helper()
		value.Limits.UpstreamHeaderTimeout, value.Limits.UpstreamIdleTimeout = header, idle
		value, err = service.PutModel(ctx, audit.Actor{}, value)
		if err != nil {
			t.Fatal(err)
		}
	}
	var sequence int64
	check := func(want string) {
		t.Helper()
		out := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"fixture","input":"hi"}`))
		service.execute(out, r, "fixture", true, nil)
		entry := nextTitleRelayTestLog(t, service, sequence)
		sequence = entry.Sequence
		if want == "" {
			if out.Code != http.StatusOK || entry.State != "succeeded" || !strings.Contains(out.Body.String(), "resp_ok") {
				t.Fatalf("request failed: %d %s, attempts %s", out.Code, out.Body, entry.Attempts)
			}
			return
		}
		assertTitleRelayTestFailure(t, entry, http.StatusBadGateway, "upstream_timeout")
		if !strings.Contains(string(entry.Attempts), want) {
			t.Fatalf("expected %q in attempts %s", want, entry.Attempts)
		}
	}
	check("first output timed out after 40ms")
	override(time.Second, 0)
	check("")
	override(time.Second, time.Second)
	check("")
	override(0, time.Second)
	check("first output timed out after 40ms")
	setRelayTimeouts(t, service, time.Second, short)
	check("")
	override(0, 0)
	check("")
	setRelayTimeouts(t, service, 0, 0)
	check("")
}

func TestDirectRoutesUseCustomHeadersAndParameters(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cfg := config.Env{DataRoot: t.TempDir(), BillingCurrency: " cny ", SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32))}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := testutil.Account(ctx, database, "test", "relay@test.local"); err != nil {
		t.Fatal(err)
	}
	if _, err := runtimesettings.Open(ctx, database); err != nil {
		t.Fatal(err)
	}
	wallet := billing.Service{DB: database, Currency: "CNY"}
	if _, err := wallet.UpdateAccount(ctx, audit.Actor{}, "test", billing.AccountUpdate{IdempotencyKey: "fixture-balance", BalanceDelta: "1"}); err != nil {
		t.Fatal(err)
	}
	authentication := auth.Service{DB: database, Config: cfg}
	token, _, err := authentication.RotateKey(ctx, audit.Actor{Identity: "test"})
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(database, authentication, cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	var upstreamCalls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		var value map[string]any
		if err := json.NewDecoder(r.Body).Decode(&value); err != nil {
			t.Error(err)
			return
		}
		if value["model"] != "target" || r.Header.Get("Authorization") != "Bearer custom" || value["temperature"] != 0.7 || value["vendor_extension"] != "preserved" {
			t.Errorf("incorrect upstream request: %v %v", value, r.Header.Get("Authorization"))
		}
		if r.URL.Path == "/v1/responses" {
			if got, ok := value["reasoning"].(map[string]any); !ok || got["effort"] != "high" || got["summary"] != "auto" {
				t.Errorf("Responses reasoning changed: %v", value["reasoning"])
			}
			if value["max_output_tokens"] != float64(32) {
				t.Error("output limit was not capped")
			}
			writeResponsesFixture(w, "hello")
			return
		}
		if value["reasoning_effort"] != "none" {
			t.Errorf("Chat Completions effort changed: %v", value["reasoning_effort"])
		}
		if r.URL.Path != "/v1/chat/completions" || value["max_tokens"] != float64(32) {
			t.Errorf("unexpected chat request: %s %v", r.URL.Path, value)
		}
		if options, ok := value["stream_options"].(map[string]any); !ok || options["include_usage"] != true {
			t.Errorf("missing upstream stream usage option: %v", value["stream_options"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range []string{
			`{"id":"chat","model":"target","choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}],"usage":null}`,
			`{"id":"chat","model":"target","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":null}`,
			`{"id":"chat","model":"target","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`,
			`[DONE]`,
		} {
			_, _ = io.WriteString(w, "data: "+frame+"\n\n")
		}
	}))
	defer upstream.Close()
	key, header, params := "upstream-key", "Bearer custom", `{"temperature":0.7,"reasoning":{"effort":"minimal"},"reasoning_effort":"minimal"}`
	channel, err := service.PutChannel(ctx, audit.Actor{}, Channel{Name: "direct", Endpoint: upstream.URL, Enabled: true,
		Protocols: []string{"responses", "completions"}, Models: []string{"target"}, Keys: []Key{{Name: "key", Enabled: true, Secret: &key}},
		Headers: []Header{{Name: "authorization", Value: &header}}, Parameters: &params})
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := service.PutModel(ctx, audit.Actor{}, Model{ID: "fixture", APIEnabled: true, InternalEnabled: true, MaxOutput: 32, Candidates: []Candidate{{ChannelID: channel.ID, Model: "target"}},
		Price:           &Price{Name: "\u6807\u51c6", Currency: "USD", Input: "0.1", Output: "1.00"},
		ReasoningLevels: []ReasoningLevel{{Level: "high", DisplayName: "\u9ad8\u6863"}, {Level: "none"}}})
	if err != nil {
		t.Fatal(err)
	}
	row, err := database.ManagedModel.Get(ctx, fixture.ID)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]json.RawMessage
	if err := json.Unmarshal([]byte(row.Config), &stored); err != nil {
		t.Fatal(err)
	}
	stored["ReasoningLevels"] = json.RawMessage("[{\"Level\":\"none\",\"APIValue\":\"\"},{\"Level\":\"high\",\"APIValue\":\"\u9ad8\u6863\"}]")
	legacy, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.ManagedModel.UpdateOneID(fixture.ID).SetConfig(string(legacy)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	saved, err := service.model(ctx, "reader", fixture.ID, false)
	if err != nil || !slices.Equal(saved.ReasoningLevels, fixture.ReasoningLevels) {
		t.Fatalf("legacy reasoning levels: %+v, %v", saved.ReasoningLevels, err)
	}
	original := `{ "model":"fixture","stream":true,"max_output_tokens":64,"vendor_extension":"preserved","temperature":0.1,"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,Y2xhcmE="}]}],"reasoning":{"effort":"high","summary":"auto"},"reasoning_effort":"none"}`
	for _, path := range []string{"/v1/responses", "/v1/chat/completions"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(original))
		req.Header.Set("Authorization", "Bearer "+token)
		out := httptest.NewRecorder()
		service.ServeHTTP(out, req)
		if out.Code != 200 || !strings.Contains(out.Body.String(), `"model":"fixture"`) {
			t.Fatalf("%s: %d %s", path, out.Code, out.Body)
		}
		logs, err := service.logs.Snapshot(ctx, requestlog.Filter{}, 0)
		if err != nil || len(logs.Entries) == 0 {
			t.Fatalf("snapshot: %+v %v", logs, err)
		}
		entry := logs.Entries[0]
		assertStreamTiming(t, entry)
		if entry.Upstream == nil || entry.Upstream.Model != "target" || entry.Upstream.KeyName != "key" || entry.TPS == nil || *entry.TPS <= 0 {
			t.Fatalf("upstream summary: %+v", entry)
		}
		want := "0.0000022"
		if path == "/v1/chat/completions" {
			want = "0.0000032"
			if strings.Contains(out.Body.String(), `"usage"`) {
				t.Fatalf("hidden billing usage reached the client: %s", out.Body)
			}
		}
		if entry.PriceName != "\u6807\u51c6" || entry.BillingCurrency != "CNY" || entry.Amount == nil || *entry.Amount != want || entry.BalanceAmount == nil || *entry.BalanceAmount != want {
			t.Fatalf("priced request %+v, want amount %s", entry, want)
		}
		assertRequestBody(t, service.logs, entry.Sequence, "input", "saved", original)
		if path == "/v1/responses" {
			assertRequestBody(t, service.logs, entry.Sequence, "output", requestlog.StateSaved, completedResponseLog(t, out.Body.Bytes()))
		} else {
			assertChatLog(t, service.logs, entry.Sequence, "fixture", "hello", false)
		}
	}
	fixture.Price = &Price{Currency: "USD", Input: "1", Output: "2", WeeklySchedule: &WeeklyPriceSchedule{Rules: []WeeklyPriceRule{
		{
			Name: "\u6d3b\u52a8\u4ef7", Weekdays: []int32{1, 2, 3, 4, 5, 6, 7}, Input: "3", CacheRead: "0.25", Output: "4",
			TimeRanges: []WeeklyPriceTimeRange{{StartTime: "00:00", EndTime: "12:00"}, {StartTime: "12:00", EndTime: "00:00"}},
		},
	}}}
	scheduled, err := service.PutModel(ctx, audit.Actor{}, fixture)
	if err != nil {
		t.Fatal(err)
	}
	logs, err := service.logs.Snapshot(ctx, requestlog.Filter{}, 0)
	if err != nil || len(logs.Entries) != 2 || logs.Tokens != 9 || !strings.Contains(string(logs.Entries[0].Price), `"output":"1.00"`) || !strings.Contains(string(logs.Entries[0].Price), `"currency":"CNY"`) {
		t.Fatalf("request history %+v: %v", logs, err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(original))
	req.Header.Set("Authorization", "Bearer "+token)
	out := httptest.NewRecorder()
	service.ServeHTTP(out, req)
	if out.Code != 200 {
		t.Fatalf("scheduled request: %d %s", out.Code, out.Body.String())
	}
	updated, err := service.logs.Snapshot(ctx, requestlog.Filter{}, 0)
	if err != nil || len(updated.Entries) != 3 {
		t.Fatalf("request history: %+v, %v", updated, err)
	}
	entry := updated.Entries[0]
	if entry.PriceVersion != scheduled.PriceVersion || string(entry.Price) != "{\"name\":\"\u6d3b\u52a8\u4ef7\",\"currency\":\"CNY\",\"input\":\"3\",\"cache_read\":\"0.25\",\"output\":\"4\"}" || entry.PriceName != "\u6d3b\u52a8\u4ef7" || entry.Amount == nil || *entry.Amount != "0.000014" {
		t.Fatalf("scheduled price snapshot: version %d, %s", entry.PriceVersion, entry.Price)
	}
	if historical := updated.Entries[1]; historical.PriceVersion != logs.Entries[0].PriceVersion || string(historical.Price) != string(logs.Entries[0].Price) {
		t.Fatalf("historical price snapshot changed: version %d, %s", historical.PriceVersion, historical.Price)
	}
	if account, err := database.Account.Get(ctx, "test"); err != nil || account.BillingBalance != "0.9999806" {
		t.Fatalf("balance after successful requests: %+v, %v", account, err)
	}
	if err := testutil.Account(ctx, database, "empty-wallet", "empty-wallet@relay.test"); err != nil {
		t.Fatal(err)
	}
	emptyToken, _, err := authentication.RotateKey(ctx, audit.Actor{Identity: "empty-wallet"})
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(original))
	req.Header.Set("Authorization", "Bearer "+emptyToken)
	rejected := httptest.NewRecorder()
	service.ServeHTTP(rejected, req)
	if rejected.Code != http.StatusPaymentRequired || !strings.Contains(rejected.Body.String(), `"insufficient_credit"`) {
		t.Fatalf("empty wallet API status: %d %s", rejected.Code, rejected.Body)
	}
	server := httptest.NewServer(service)
	defer server.Close()
	socket, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + emptyToken}}})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	if err := wsjson.Write(ctx, socket, map[string]any{"type": "response.create", "model": fixture.ID, "input": "hello"}); err != nil {
		t.Fatal(err)
	}
	_, socketError, err := socket.Read(ctx)
	if err != nil || !strings.Contains(string(socketError), `"insufficient_credit"`) {
		t.Fatalf("empty wallet WebSocket frame: %s %v", socketError, err)
	}
	socketFailure := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Protocol == "responses.websocket" })
	assertRequestBody(t, service.logs, socketFailure.Sequence, "output", requestlog.StateSaved, string(socketError))
	agent, err := service.AgentModel(ctx, "empty-wallet", fixture.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = agent.Generate(ctx, model.Call{Prompt: []model.Message{model.NewUserMessage("hello")}})
	if failure := DiagnoseFailure(err); failure.Code != "insufficient_credit" || failure.HTTPStatus != http.StatusPaymentRequired {
		t.Fatalf("empty wallet Agent failure: %+v %v", failure, err)
	}
	if got := upstreamCalls.Load(); got != 3 {
		t.Fatalf("empty wallet contacted upstream: expected 3 total calls, got %d", got)
	}
	if _, _, err := authentication.RotateKey(ctx, audit.Actor{Identity: "test"}); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	out = httptest.NewRecorder()
	service.ServeHTTP(out, req)
	if out.Code != 401 {
		t.Fatal("old API key remained active")
	}
	out = httptest.NewRecorder()
	service.ServeHTTP(out, httptest.NewRequest(http.MethodPost, "/v1/messages", nil))
	if out.Code != 404 {
		t.Fatal("removed protocol still accepted")
	}
}

func writeResponsesFixture(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	resource := `{"id":"resp_up","object":"response","created_at":1,"completed_at":2,"status":"completed","model":"upstream","output":[{"type":"message","id":"msg_up","status":"completed","role":"assistant","content":[{"type":"output_text","text":` + strconv.Quote(text) + `,"annotations":[]}]}],"usage":{"input_tokens":2,"output_tokens":2,"total_tokens":4,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}}`
	for _, event := range []string{
		`{"type":"response.created","sequence_number":0,"response":` + resource + `}`,
		`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"msg_up","status":"in_progress","role":"assistant","content":[]}}`,
		`{"type":"response.output_text.delta","sequence_number":2,"item_id":"msg_up","output_index":0,"content_index":0,"delta":` + strconv.Quote(text) + `}`,
		`{"type":"response.completed","sequence_number":3,"response":` + resource + `}`,
	} {
		_, _ = io.WriteString(w, "data: "+event+"\n\n")
	}
}

func TestCoreRelayContinuationAndAgentTransport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	file := filepath.Join(t.TempDir(), "diagnostics.jsonl")
	cfg := config.Env{DataRoot: t.TempDir(), SecretsConfigKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), Debug: true, LogFile: file}
	database, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	authentication := auth.Service{DB: database, Config: cfg}
	tokens := make(map[string]string)
	for _, account := range []string{"one", "two"} {
		if err := testutil.Account(ctx, database, account, account+"@test.local"); err != nil {
			t.Fatal(err)
		}
		token, _, err := authentication.RotateKey(ctx, audit.Actor{Identity: account})
		if err != nil {
			t.Fatal(err)
		}
		tokens[account] = token
	}
	logger, closeLogs, err := logging.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogs()
	service, err := New(database, authentication, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	const (
		basePrompt           = "fixture framework base"
		policyPrompt         = "fixture tool policy"
		developerPrompt      = basePrompt + "\n\n" + policyPrompt
		contextText          = "fixture workspace rules"
		userText             = "fixture layered agent request"
		fallbackInstructions = "channel fallback instructions"
		explicitInstructions = "request explicit instructions"
		agentExplicitInput   = "agent explicit input"
	)
	var checkedPrompts atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Stream          bool
			Model           string
			Instructions    json.RawMessage
			Input           json.RawMessage
			Messages        json.RawMessage
			Reasoning       struct{ Effort string }
			ReasoningEffort string `json:"reasoning_effort"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		if strings.Contains(string(input.Input)+string(input.Messages), userText) {
			checkedPrompts.Add(1)
			body := input.Input
			roles := []string{"developer", "user", "user"}
			texts := []string{developerPrompt, contextText, userText}
			if r.URL.Path == "/v1/chat/completions" {
				body = input.Messages
			}
			if input.Instructions != nil {
				t.Errorf("%s unexpectedly sent top-level instructions %s", r.URL.Path, input.Instructions)
			}
			var messages []struct {
				Role    string
				Content json.RawMessage
			}
			if err := json.Unmarshal(body, &messages); err != nil || len(messages) != len(roles) {
				t.Errorf("%s prompt layers: %s (%v)", r.URL.Path, body, err)
			} else {
				for index, message := range messages {
					if message.Role != roles[index] || !strings.Contains(string(message.Content), strconv.Quote(texts[index])) {
						t.Errorf("%s prompt layer %d: %+v", r.URL.Path, index, message)
					}
				}
			}
		}
		var expectedInstructions string
		switch {
		case string(input.Input) == `"socket"`, strings.Contains(string(input.Input), "public fallback input"):
			expectedInstructions = fallbackInstructions
		case string(input.Input) == `"existing stream"`, strings.Contains(string(input.Input), "public explicit input"), strings.Contains(string(input.Input), agentExplicitInput):
			expectedInstructions = explicitInstructions
		}
		if expectedInstructions != "" && string(input.Instructions) != strconv.Quote(expectedInstructions) {
			t.Errorf("%s input %s sent instructions %s, want %q", r.URL.Path, input.Input, input.Instructions, expectedInstructions)
		}
		if r.URL.Path == "/v1/chat/completions" {
			if input.Model != "chat-target" {
				t.Errorf("completions model %q", input.Model)
			}
			if !input.Stream {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"chat","model":"chat-target","choices":[{"index":0,"message":{"role":"assistant","content":"chat route"},"finish_reason":"stop"}]}`)
				return
			}
			text := input.ReasoningEffort
			if text == "" {
				text = "chat route"
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"id":"cmpl","model":"chat-target","choices":[{"index":0,"delta":{"content":`+strconv.Quote(text)+`},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		if r.URL.Path == "/v1/responses/compact" {
			if string(input.Input) == `"unsupported"` {
				w.WriteHeader(404)
				return
			}
			_, _ = io.WriteString(w, `{"object":"response.compaction","output":[{"type":"compaction","encrypted_content":"opaque"}]}`)
			return
		}
		if input.Model != "target" && input.Model != "replacement" {
			t.Errorf("upstream model %q", input.Model)
		}
		text := input.Reasoning.Effort
		if text == "" {
			text = "answer"
		}
		if input.Model == "replacement" {
			text = "new route"
		}
		if !input.Stream {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "native", "status": "completed", "model": input.Model, "output": []any{
				map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]string{"type": "output_text", "text": text}}},
			}})
			return
		}
		writeResponsesFixture(w, text)
	}))
	defer upstream.Close()
	defaults := `{"instructions":` + strconv.Quote(fallbackInstructions) + `}`
	responses, err := service.PutChannel(ctx, audit.Actor{}, Channel{Name: "responses", Endpoint: upstream.URL, Enabled: true,
		Protocols: []string{"responses"}, Models: []string{"target", "replacement"}, Parameters: &defaults})
	if err != nil {
		t.Fatal(err)
	}
	both, err := service.PutChannel(ctx, audit.Actor{}, Channel{Name: "both", Endpoint: upstream.URL, Enabled: true, Protocols: []string{"responses", "completions"}, Models: []string{"chat-target"}})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := service.PutChannel(ctx, audit.Actor{}, Channel{Name: "chat", Endpoint: upstream.URL, Enabled: true,
		Protocols: []string{"completions"}, Models: []string{"chat-target"}, Parameters: &defaults})
	if err != nil {
		t.Fatal(err)
	}
	levels := []ReasoningLevel{{Level: "none", DisplayName: "\u5173\u95ed"}, {Level: "low", DisplayName: "\u4f4e"}, {Level: "high", DisplayName: "\u4e2d"}, {Level: "max", DisplayName: "\u9ad8"}}
	for _, entry := range []Model{
		{ID: "fixture", APIEnabled: true, InternalEnabled: true, ReasoningLevels: []ReasoningLevel{{Level: "high", DisplayName: "\u9ad8\u6863"}}, Candidates: []Candidate{{ChannelID: responses.ID, Model: "target"}}},
		{ID: "named-responses", InternalEnabled: true, ReasoningLevels: levels, Candidates: []Candidate{{ChannelID: responses.ID, Model: "target"}}},
		{ID: "named-completions", InternalEnabled: true, ReasoningLevels: levels, Candidates: []Candidate{{ChannelID: chat.ID, Model: "chat-target"}}},
		{ID: "responses-only", APIEnabled: true, Candidates: []Candidate{{ChannelID: responses.ID, Model: "target"}}},
		{ID: "completions-only", APIEnabled: true, Candidates: []Candidate{{ChannelID: chat.ID, Model: "chat-target"}}},
		{ID: "dual", APIEnabled: true, Candidates: []Candidate{{ChannelID: both.ID, Model: "chat-target"}}},
	} {
		if _, err := service.PutModel(ctx, audit.Actor{}, entry); err != nil {
			t.Fatal(err)
		}
	}
	send := func(account, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+tokens[account])
		out := httptest.NewRecorder()
		service.ServeHTTP(out, req)
		return out
	}
	first := send("one", "/v1/responses", `{"model":"fixture","input":[{"role":"developer","content":"public host policy"},{"role":"user","content":"public fallback input"}]}`)
	var result struct{ ID string }
	if err := json.Unmarshal(first.Body.Bytes(), &result); err != nil || result.ID == "" || first.Code != 200 {
		t.Fatalf("initial response %d %s", first.Code, first.Body)
	}
	body := `{"model":"fixture","input":"next","previous_response_id":` + strconv.Quote(result.ID) + `}`
	if out := send("two", "/v1/responses", body); out.Code != 400 {
		t.Fatalf("cross-account continuation: %d", out.Code)
	}
	if out := send("one", "/v1/responses", body); out.Code != 200 {
		t.Fatalf("same-account continuation: %d %s", out.Code, out.Body)
	}
	if out := send("one", "/v1/responses/compact", body); out.Code != 200 || !strings.Contains(out.Body.String(), "response.compaction") {
		t.Fatalf("compact: %d %s", out.Code, out.Body)
	}
	compact := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Alias == "fixture" })
	var compactAttempts []requestlog.Attempt
	if err := json.Unmarshal(compact.Attempts, &compactAttempts); err != nil || len(compactAttempts) != 1 ||
		len(compactAttempts[0].Errors) != 0 || compact.State != "succeeded" {
		t.Fatalf("native compact: %s %v", compact.Attempts, err)
	}
	for _, alias := range []string{"fixture", "completions-only"} {
		if out := send("one", "/v1/responses/compact", `{"model":"`+alias+`","input":"unsupported"}`); out.Code != 400 || !strings.Contains(out.Body.String(), "conversion_error") {
			t.Fatalf("unsupported compact: %d %s", out.Code, out.Body)
		}
	}
	if out := send("one", "/v1/responses", `{"model":"fixture","input":"public explicit input","instructions":`+strconv.Quote(explicitInstructions)+`}`); out.Code != 200 {
		t.Fatalf("explicit public instructions: %d %s", out.Code, out.Body)
	}
	if out := send("one", "/v1/chat/completions", `{"model":"dual","messages":[{"role":"user","content":"test"}]}`); out.Code != 200 || !strings.Contains(out.Body.String(), "chat route") {
		t.Fatalf("matching chat route: %d %s", out.Code, out.Body)
	}
	if out := send("one", "/v1/chat/completions", `{"model":"responses-only","messages":[{"role":"user","content":"convert"}]}`); out.Code != 200 || !strings.Contains(out.Body.String(), "answer") {
		t.Fatalf("converted completions: %d %s", out.Code, out.Body)
	}
	if out := send("one", "/v1/responses", `{"model":"completions-only","input":"convert"}`); out.Code != 200 || !strings.Contains(out.Body.String(), "chat route") {
		t.Fatalf("converted responses: %d %s", out.Code, out.Body)
	}
	convertedChat := send("one", "/v1/chat/completions", `{"model":"responses-only","messages":[{"role":"user","content":"convert"}],"stream":true,"stream_options":{"include_usage":true}}`)
	if convertedChat.Code != http.StatusOK || !strings.Contains(convertedChat.Body.String(), `data: [DONE]`) {
		t.Fatalf("converted chat stream: %d %s", convertedChat.Code, convertedChat.Body)
	}
	convertedChatLog := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Alias == "responses-only" })
	assertChatLog(t, service.logs, convertedChatLog.Sequence, "responses-only", "answer", true)
	convertedResponses := send("one", "/v1/responses", `{"model":"completions-only","input":"convert","stream":true}`)
	if convertedResponses.Code != http.StatusOK {
		t.Fatalf("converted Responses stream: %d %s", convertedResponses.Code, convertedResponses.Body)
	}
	convertedResponsesLog := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Alias == "completions-only" })
	assertRequestBody(t, service.logs, convertedResponsesLog.Sequence, "output", requestlog.StateSaved, completedResponseLog(t, convertedResponses.Body.Bytes()))
	if out := send("one", "/v1/responses", `{"model":"unknown","input":"test"}`); out.Code != http.StatusNotFound {
		t.Fatalf("unknown alias: %d %s", out.Code, out.Body)
	}
	server := httptest.NewServer(service)
	defer server.Close()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + tokens["one"]}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	rawSocket := `{ "type":"response.create", "model":"fixture", "input":"socket", "store":false, "reasoning":{"effort":"high"} }`
	if err := ws.Write(ctx, websocket.MessageText, []byte(rawSocket)); err != nil {
		t.Fatal(err)
	}
	var socketOutput strings.Builder
	var socketFinal json.RawMessage
	for {
		_, frame, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		socketOutput.Write(frame)
		socketOutput.WriteByte('\n')
		var event struct {
			Type     string
			Response json.RawMessage
		}
		if err := json.Unmarshal(frame, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "response.completed" {
			socketFinal = event.Response
			break
		}
		if event.Type == "response.failed" || event.Type == "error" {
			t.Fatalf("WebSocket event %q", event.Type)
		}
	}
	if !strings.Contains(socketOutput.String(), `"delta":"high"`) {
		t.Fatalf("WebSocket effort changed: %s", socketOutput.String())
	}
	socketEntry := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.Protocol == "responses.websocket" })
	assertRequestBody(t, service.logs, socketEntry.Sequence, "input", "saved", rawSocket)
	assertRequestBody(t, service.logs, socketEntry.Sequence, "output", requestlog.StateSaved, string(socketFinal))
	const runID = "fixture-agent-run"
	runCtx := logging.WithRunID(ctx, runID)
	for _, alias := range []string{"named-responses", "named-completions"} {
		agent, err := service.AgentModel(ctx, "one", alias, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, level := range levels {
			stream, err := agent.Stream(runCtx, model.Call{Prompt: []model.Message{
				model.NewDeveloperMessage(developerPrompt),
				model.NewUserMessage(contextText), model.NewUserMessage(userText),
			},
				ProviderOptions: model.ProviderOptions{ReasoningEffort: model.ReasoningEffortOption(model.ReasoningEffort(level.Level))}})
			if err != nil {
				t.Fatal(err)
			}
			var text strings.Builder
			for part := range stream {
				if part.Type == model.StreamPartTypeTextDelta {
					text.WriteString(part.Delta)
				}
			}
			if text.String() != level.Level {
				t.Fatalf("%s level %s: upstream received %q", alias, level.Level, text.String())
			}
		}
	}
	if got := checkedPrompts.Load(); got != int64(2*len(levels)) {
		t.Fatalf("upstream received %d layered prompts, expected %d", got, 2*len(levels))
	}
	agent, err := service.AgentModel(ctx, "one", "named-responses", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Generate(ctx, model.Call{
		Prompt:          []model.Message{model.NewDeveloperMessage(developerPrompt), model.NewUserMessage(agentExplicitInput)},
		ProviderOptions: model.ProviderOptions{Instructions: new(explicitInstructions)},
	}); err != nil {
		t.Fatalf("explicit agent instructions: %v", err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	logs := string(raw)
	var correlated int
	for line := range strings.SplitSeq(logs, "\n") {
		if strings.Contains(line, `"msg":"model relay started"`) && strings.Contains(line, `"protocol":"agent"`) &&
			strings.Contains(line, `"run_id":"`+runID+`"`) {
			correlated++
		}
	}
	if correlated != 2*len(levels) {
		t.Errorf("matched %d internal requests by run id, expected %d", correlated, 2*len(levels))
	}
	for _, private := range []string{basePrompt, policyPrompt, contextText, userText} {
		if strings.Contains(logs, private) {
			t.Error("application logs exposed an internal model prompt")
		}
	}
	route, err := service.model(ctx, "reader", "fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	route.Candidates[0].Model = "replacement"
	if _, err := service.PutModel(ctx, audit.Actor{}, route); err != nil {
		t.Fatal(err)
	}
	if out := send("one", "/v1/responses", `{"model":"fixture","input":"updated"}`); out.Code != 200 || !strings.Contains(out.Body.String(), "new route") {
		t.Fatalf("updated route: %d %s", out.Code, out.Body)
	}
	if err := wsjson.Write(ctx, ws, map[string]any{"type": "response.create", "model": "fixture", "input": "existing stream", "instructions": explicitInstructions}); err != nil {
		t.Fatal(err)
	}
	for {
		var event struct {
			Type     string
			Response json.RawMessage
		}
		if err := wsjson.Read(ctx, ws, &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "response.completed" {
			if !strings.Contains(string(event.Response), "new route") {
				t.Fatalf("existing WebSocket did not pick up the new route: %s", event.Response)
			}
			break
		}
		if event.Type == "response.failed" || event.Type == "error" {
			t.Fatalf("WebSocket event %q", event.Type)
		}
	}
}

func TestStickyFailoverReplaysContinuationAndDoesNotReplayPartialStreams(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "diagnostics.jsonl")
	cfg := config.Env{DataRoot: t.TempDir(), Debug: true, LogFile: file}
	root, err := testutil.Open(ctx, cfg.DataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := testutil.Account(ctx, root, "account", "fixture@example.test"); err != nil {
		t.Fatal(err)
	}
	authenticator := auth.Service{DB: root, Config: config.Env{SecretsConfigKey: testutil.SecretsConfigKey}}
	token, _, err := authenticator.RotateKey(ctx, audit.Actor{Identity: "account"})
	if err != nil {
		t.Fatal(err)
	}
	logger, closeLogs, err := logging.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeLogs()
	service, err := New(root, authenticator, cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	var firstHits, secondHits atomic.Int32
	const privateError = "fixture private upstream failure detail"
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstHits.Add(1)
		var body struct {
			Input    string
			Previous string `json:"previous_response_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch body.Input {
		case "partial":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")
			w.(http.Flusher).Flush()
		case "replay":
			if body.Previous != "first-id" {
				t.Errorf("missing native continuation: %+v", body)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(429)
			_, _ = io.WriteString(w, `{"error":{"message":`+strconv.Quote(privateError)+`}}`)
		case "invalid":
			w.WriteHeader(400)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"first-id","status":"completed","output":[{"id":"old-item","type":"message","role":"assistant","content":[{"type":"output_text","text":"old answer"}]}]}`)
		}
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondHits.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "replay") && (!strings.Contains(string(raw), "old answer") || strings.Contains(string(raw), "previous_response_id") || strings.Contains(string(raw), "old-item")) {
			t.Errorf("replayed body is not portable: %s", raw)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"backup-id","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"backup answer"}]}]}`)
	}))
	defer second.Close()
	var candidates []Candidate
	for _, address := range []string{first.URL, second.URL} {
		channel, err := service.PutChannel(ctx, audit.Actor{}, Channel{Name: "fixture", Endpoint: address, Enabled: true, Protocols: []string{"responses"}, Models: []string{"upstream"}})
		if err != nil {
			t.Fatal(err)
		}
		candidates = append(candidates, Candidate{ChannelID: channel.ID, Model: "upstream"})
	}
	value, err := service.PutModel(ctx, audit.Actor{}, Model{ID: "fixture", APIEnabled: true, Candidates: candidates, Automatic: true})
	if err != nil {
		t.Fatal(err)
	}
	const requestID, privateQuery = "fixture-request-id", "fixture-private-query"
	send := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequestWithContext(logging.WithRequestID(ctx, requestID), http.MethodPost, "/v1/responses?secret="+privateQuery, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		out := httptest.NewRecorder()
		service.ServeHTTP(out, request)
		return out
	}
	if out := send(`{"model":"fixture","input":"seed"}`); out.Code != 200 {
		t.Fatalf("seed: %d %s", out.Code, out.Body)
	}
	if out := send(`{"model":"fixture","input":"replay","previous_response_id":"first-id"}`); out.Code != 200 || !strings.Contains(out.Body.String(), "backup answer") {
		t.Fatalf("replay: %d %s", out.Code, out.Body)
	}
	if out := send(`{"model":"fixture","input":"sticky"}`); out.Code != 200 || firstHits.Load() != 2 || secondHits.Load() != 2 {
		t.Fatalf("sticky: %d hits: %d %d", out.Code, firstHits.Load(), secondHits.Load())
	}
	value, err = service.model(ctx, "reader", value.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	value.Active = 0
	if _, err = service.PutModel(ctx, audit.Actor{}, value); err != nil {
		t.Fatal(err)
	}
	if out := send(`{"model":"fixture","input":"invalid"}`); out.Code != 400 || secondHits.Load() != 2 {
		t.Fatalf("invalid request was retried: %d %s", out.Code, out.Body)
	}
	out := send(`{"model":"fixture","input":"partial","stream":true}`)
	if out.Code != 200 || !strings.Contains(out.Body.String(), "upstream_error") || secondHits.Load() != 2 {
		t.Fatalf("partial stream: %d %s", out.Code, out.Body)
	}
	partial := waitRequestLog(t, ctx, service.logs, func(e requestlog.Entry) bool { return e.State == "failed" && e.Status == 502 })
	assertStreamTiming(t, partial)
	var failures []requestlog.Attempt
	if err := json.Unmarshal(partial.Attempts, &failures); err != nil || len(failures) != 1 ||
		len(failures[0].Errors) != 1 || failures[0].Errors[0].Code != "upstream_stream_interrupted" || partial.TPS != nil {
		t.Fatalf("stream interruption was not recorded: %s %v", partial.Attempts, err)
	}
	assertRequestBody(t, service.logs, partial.Sequence, "output", requestlog.StateInterrupted, "")
	if out := send(`{"model":"fixture","input":"after partial"}`); out.Code != 200 || secondHits.Load() != 3 {
		t.Fatalf("partial failure did not switch future requests: %d %s", out.Code, out.Body)
	}
	value, err = service.model(ctx, "reader", value.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	value.Active, value.Automatic = 0, false
	if _, err = service.PutModel(ctx, audit.Actor{}, value); err != nil {
		t.Fatal(err)
	}
	if out := send(`{"model":"fixture","input":"replay","previous_response_id":"first-id"}`); out.Code != 429 || secondHits.Load() != 3 {
		t.Fatalf("manual selection retried: %d %s", out.Code, out.Body)
	}
	closeLogs()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	logs := string(raw)
	for _, diagnostic := range []string{
		"model relay started", "model relay candidate finished", "model relay finished", `"fallback":true`, `"state":"succeeded"`,
		`"state":"failed"`, `"request_log_id":`, `"request_id":"` + requestID + `"`,
	} {
		if !strings.Contains(logs, diagnostic) {
			t.Errorf("missing diagnostic %q in %s", diagnostic, logs)
		}
	}
	for _, private := range []string{privateError, privateQuery, "old answer", "backup answer", "first-id", token} {
		if strings.Contains(logs, private) {
			t.Error("application logs exposed request or upstream data")
		}
	}
}
