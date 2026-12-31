package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/testutil/toolfixture"
	"clara/pkg/appwire"
)

func TestDesktopToolsWithoutDevice(t *testing.T) {
	fixture := testLibrary(t, 0)
	app := fixture.app
	db := app.Auth.DB
	app.Agents = agent.New(db, app.Blobs, nil, nil, 1, app.Log).Services
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/tools/search" || r.Header.Get("Authorization") != "Bearer private-credential" {
			t.Error("bad search channel")
		}
		io.WriteString(w, `{"results":[{"title":"Target","url":"https://example.test/doc","summary":"found it"}]}`)
	}))
	defer upstream.Close()
	ch := toolfixture.Enable(t, db, toolchannel.Channel{Kind: toolchannel.Search, Provider: "deepseek", Endpoint: upstream.URL, Secret: "private-credential"})
	app.Agents.ToolChannels = ch
	if err := ch.Wallet.EnsureCurrency(t.Context()); err != nil {
		t.Fatal(err)
	}
	browser := fixture.token["one"]
	token := desktopModelLogin(t, app, browser)
	handler := app.Handler(app.Auth.Config)
	request := func(token, body string, status int, names ...string) string {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		req := httptest.NewRequestWithContext(t.Context(), method, "/api/desktop/tools", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if len(names) != 0 {
			req.Header.Set(appwire.ToolNameHeader, names[0])
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: status %d, expected %d: %s", method, w.Code, status, w.Body)
		}
		return w.Body.String()
	}
	request(browser, "", 401)
	raw := request(token, "", 200)
	var catalog appwire.CloudTools
	if err := json.Unmarshal([]byte(raw), &catalog); err != nil || len(catalog.Tools) != 1 || catalog.Tools[0].Info.Name != "clara__web__search" || strings.Contains(raw, "private-credential") || strings.Contains(raw, upstream.URL) {
		t.Fatalf("bad desktop catalog: %s", raw)
	}
	request(token, `{"name":"shell","input":{}}`, 409)
	request(token, `{"name":"clara__web__search"}`, 400)
	body := `{"name":"clara__web__search","input":{"query":"test"}}`
	request(token, `{"name":"shell","input":{}}`, 400, catalog.Tools[0].Info.Name)
	request(token, body, 200)
	if got := request(token, body, 200, catalog.Tools[0].Info.Name); !strings.Contains(got, "found it") {
		t.Fatalf("search failed: %s", got)
	}
}
