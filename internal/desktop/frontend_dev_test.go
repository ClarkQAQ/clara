package desktop

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestFrontendDevelopmentProxy(t *testing.T) {
	const viteHTML = `<!doctype html><html><head><script type="module" src="/@vite/client"></script></head></html>`
	vite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("Vite received credentials belonging to the native application")
		}
		if r.Header.Get("Sec-WebSocket-Protocol") == "vite-hmr" {
			if r.URL.Path != "/" || r.URL.Query().Get("token") != "fixture" || r.Header.Get("Origin") == "" {
				t.Error("incomplete Vite WebSocket request")
			}
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
				InsecureSkipVerify: true, Subprotocols: []string{"vite-hmr"},
			})
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.CloseNow()
			if err := ws.Write(r.Context(), websocket.MessageText, []byte("vite update")); err != nil {
				t.Error(err)
			}
			return
		}
		switch r.URL.Path {
		case "/":
			if r.Header.Get("Accept-Encoding") != "identity" || r.Header.Get("If-None-Match") != "" ||
				r.Header.Get("If-Modified-Since") != "" {
				t.Error("the upstream representation of the page must be complete and uncompressed")
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("ETag", `"vite-page"`)
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			http.SetCookie(w, &http.Cookie{Name: localCookie, Value: "upstream"})
			_, _ = io.WriteString(w, viteHTML)
		case "/@vite/client":
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = io.WriteString(w, "console.log('vite')")
		default:
			t.Errorf("unexpected native request forwarded to Vite: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer vite.Close()

	app, launch, err := Start(Options{
		Home: t.TempDir(), Code: "unused", Credentials: &memoryCredentials{}, FrontendDevURL: vite.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: time.Second * 5}
	get := func(address string) (*http.Response, string) {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer desktop-fixture")
		request.Header.Set("If-None-Match", `"old"`)
		request.Header.Set("If-Modified-Since", time.Now().UTC().Format(http.TimeFormat))
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response, string(body)
	}

	index, body := get(launch)
	want := strings.Replace(viteHTML, "<head>", "<head><script>window.__CLARA_DESKTOP__=true</script>", 1)
	if index.StatusCode != http.StatusOK || body != want || index.ContentLength != int64(len(want)) ||
		index.Header.Get("Cache-Control") != "no-store" || index.Header.Get("ETag") != "" ||
		index.Header.Get("Last-Modified") != "" || index.Header.Get("Set-Cookie") != "" {
		t.Fatalf("unexpected development document: status=%d, headers=%v, body=%q", index.StatusCode, index.Header, body)
	}
	module, body := get(app.origin + "/@vite/client")
	if module.StatusCode != http.StatusOK || body != "console.log('vite')" {
		t.Fatalf("unexpected Vite module: status=%d, body=%q", module.StatusCode, body)
	}
	health, _ := get(app.origin + "/api/health")
	if health.StatusCode != http.StatusNoContent || health.Header.Get("X-Clara-Status") != "ok" {
		t.Fatalf("native health route was not served: %d", health.StatusCode)
	}
	status, body := get(app.origin + "/desktop/status")
	if status.StatusCode != http.StatusOK || !strings.Contains(body, `"authenticated":false`) {
		t.Fatalf("native status route was not served: status=%d, body=%q", status.StatusCode, body)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(app.origin, "http") + "/?token=fixture"
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: client, Subprotocols: []string{"vite-hmr"}, HTTPHeader: http.Header{
			"Origin":        {app.origin},
			"Authorization": {"Bearer desktop-fixture"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	_, message, err := ws.Read(ctx)
	if err != nil || string(message) != "vite update" {
		t.Fatalf("Vite message %q: %v", message, err)
	}
}
