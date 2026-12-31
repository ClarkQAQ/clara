package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/testutil"
)

func TestPublicModelPrompt(t *testing.T) {
	ctx := t.Context()
	s := backupRelay(t, 3, "USD")
	if err := testutil.Account(ctx, s.DB, "user", "user@test.local"); err != nil {
		t.Fatal(err)
	}
	type message struct{ Role, Content string }
	type request struct {
		Instructions string
		Input        json.RawMessage
		Messages     []message
	}
	requests := make(chan request, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body request
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		_, _ = io.WriteString(w, `{"status":"completed","output":[]}`)
	}))
	defer upstream.Close()
	channel, err := s.PutChannel(ctx, audit.Actor{}, Channel{
		Name: "upstream", Enabled: true, Endpoint: upstream.URL, Protocols: []string{"responses", "completions"},
		Models: []string{"target"}, Parameters: new(`{"instructions":"default"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	route, err := s.PutModel(ctx, audit.Actor{}, Model{ID: "alias", APIEnabled: true, InternalEnabled: true,
		AllRequestsPrompt: "all requests", AgentPrompt: "agent only", Candidates: []Candidate{{ChannelID: channel.ID, Model: "target"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	send := func(path, body string, internal bool) request {
		t.Helper()
		out := httptest.NewRecorder()
		s.execute(out, httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body)), "user", internal, nil)
		if out.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, out.Code, out.Body)
		}
		return <-requests
	}
	const explicit = `{"model":"alias","input":"hello","instructions":"client"}`
	for _, path := range []string{"/v1/responses", "/v1/responses/compact"} {
		if got := send(path, explicit, false); got.Instructions != "all requests\n\nclient" || string(got.Input) != `"hello"` {
			t.Fatalf("%s: explicit instructions %+v", path, got)
		}
		if got := send(path, `{"model":"alias","input":"hello"}`, false); got.Instructions != "all requests\n\ndefault" {
			t.Fatalf("%s: channel instructions %+v", path, got)
		}
	}
	const internal = `[{"role":"developer","content":"all requests\n\nbase\n\nagent only"}]`
	if got := send("/v1/responses", `{"model":"alias","input":`+internal+`}`, true); got.Instructions != "" || string(got.Input) != internal {
		t.Fatalf("internal request received extra instructions: %s %s", got.Instructions, got.Input)
	}
	chat := send("/v1/chat/completions", `{"model":"alias","messages":[{"role":"system","content":"client"},{"role":"user","content":"hello"}]}`, false)
	if !slices.Equal(chat.Messages, []message{{"developer", "all requests"}, {"system", "client"}, {"user", "hello"}}) {
		t.Fatalf("chat messages %+v", chat.Messages)
	}
	route.AllRequestsPrompt = "  \n "
	if _, err := s.PutModel(ctx, audit.Actor{}, route); err != nil {
		t.Fatal(err)
	}
	if got := send("/v1/responses", explicit, false); got.Instructions != "client" {
		t.Fatalf("cleared prefix %q", got.Instructions)
	}
}

func TestPublicModelPromptRequestBudget(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	s, _ := newTitleRelayTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"status":"completed","output":[]}`)
	})
	route, err := s.cachedModel(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	route.APIEnabled = true
	route.AllRequestsPrompt = "all requests"
	if _, err := s.PutModel(ctx, audit.Actor{}, route); err != nil {
		t.Fatal(err)
	}
	const body = `{"model":"fixture","input":"hello"}`
	limit := len(`{"model":"fixture","input":"hello","instructions":"all requests"}`)
	settings := s.Auth.Settings
	for _, size := range []int{limit, limit - 1} {
		if _, err := settings.Update(ctx, audit.Actor{}, settings.Current().Revision, func(next *runtimesettings.Values) error {
			next.Overrides.ModelRequestBytes = size
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		s.execute(out, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(body)), "fixture", false, nil)
		if size == limit && out.Code != 200 || size < limit && (out.Code != 413 || !strings.Contains(out.Body.String(), "request_too_large")) {
			t.Fatalf("limit %d: %d %s", size, out.Code, out.Body)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls %d", calls.Load())
	}
}
