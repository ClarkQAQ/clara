package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"clara/internal/apperror"
	"clara/internal/auth"
	"clara/internal/config"
	"clara/internal/db/entstore"
	"clara/pkg/appwire"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestDesktopReverseConnection(t *testing.T) {
	forEachServerDatabase(t, func(t *testing.T, store *entstore.Store) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cfg := config.Env{SessionTTL: time.Hour}
		authentication := auth.Service{DB: store, Config: cfg}
		site := httptest.NewServer((&Server{Auth: authentication}).Handler(cfg))
		defer site.Close()
		owner := seedServerAccount(t, ctx, store, "desktop-owner@test.local", false)
		other := seedServerAccount(t, ctx, store, "desktop-other@test.local", false)
		browser, err := authentication.Issue(ctx, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		otherBrowser, err := authentication.Issue(ctx, other.ID)
		if err != nil {
			t.Fatal(err)
		}
		const redirect = "http://127.0.0.1:32123/oauth/callback"
		const verifier = "reverse-fixture-verifier-0123456789-0123456789"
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

		deviceURL := "ws" + strings.TrimPrefix(site.URL, "http") + "/api/desktop/connect?device_id=laptop&device_name="
		dial := func(name, token string) (*websocket.Conn, *http.Response, error) {
			return websocket.Dial(ctx, deviceURL+url.QueryEscape(name), &websocket.DialOptions{
				HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
			})
		}
		if conn, response, err := dial("Laptop", browser); err == nil || response == nil || response.StatusCode != http.StatusUnauthorized {
			if conn != nil {
				_ = conn.CloseNow()
			}
			t.Fatalf("browser connection = %v, %v", response, err)
		}
		conn, _, err := dial("Laptop", desktop)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		post := func(path, token, body string) (int, string, string, error) {
			r, err := http.NewRequestWithContext(ctx, http.MethodPost, site.URL+"/api/desktop/"+path, strings.NewReader(body))
			if err != nil {
				return 0, "", "", err
			}
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("Content-Type", "application/json")
			response, err := site.Client().Do(r)
			if err != nil {
				return 0, "", "", err
			}
			defer response.Body.Close()
			raw, err := io.ReadAll(response.Body)
			return response.StatusCode, response.Header.Get(apperror.HTTPCodeHeader), string(raw), err
		}
		list := func(token string) []appwire.DesktopDevice {
			t.Helper()
			status, _, raw, err := post("devices", token, "")
			var devices appwire.DesktopDevices
			if err != nil || status != 200 || json.Unmarshal([]byte(raw), &devices) != nil {
				t.Fatalf("device list = %d %s, %v", status, raw, err)
			}
			return devices.Devices
		}
		awaitDevice := func(name string, online bool) {
			t.Helper()
			for ctx.Err() == nil {
				items := list(browser)
				if len(items) == 1 && items[0].ID == "laptop" && items[0].Name == name && items[0].Online == online && items[0].LastSeenAt > 0 {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatal("desktop did not reach the expected connection state")
		}
		awaitDevice("Laptop", true)
		if devices := list(otherBrowser); len(devices) != 0 {
			t.Fatalf("saw another account's devices: %+v", devices)
		}
		const request = `{"device_id":"laptop","request_id":"req-1","method":"history","params":{"session_id":"local"}}`
		if status, reason, _, err := post("call", otherBrowser, request); err != nil || status != http.StatusServiceUnavailable || reason != "device_offline" {
			t.Fatalf("cross-account call = %d %s, %v", status, reason, err)
		}
		if status, reason, _, err := post("call", browser, strings.Replace(request, "history", "config/setup", 1)); err != nil || status != http.StatusBadRequest || reason != "desktop_request_invalid" {
			t.Fatalf("unrecognized local method = %d %s, %v", status, reason, err)
		}

		peerResult := make(chan error, 1)
		go func() {
			var message appwire.DesktopEnvelope
			if err := wsjson.Read(ctx, conn, &message); err != nil {
				peerResult <- err
				return
			}
			if message.Version != appwire.DesktopVersion || message.Method != "history" || message.ID != "req-1" || string(message.Params) != `{"session_id":"local"}` {
				t.Errorf("relayed frame = %+v", message)
			}
			peerResult <- wsjson.Write(ctx, conn, appwire.DesktopEnvelope{Version: appwire.DesktopVersion, ID: message.ID,
				Result: json.RawMessage(`{"turns":[]}`)})
		}()
		if status, _, body, err := post("call", browser, request); err != nil || status != http.StatusOK || body != `{"turns":[]}` {
			t.Fatalf("desktop response = %d %s, %v", status, body, err)
		}
		if err := <-peerResult; err != nil {
			t.Fatal(err)
		}
		if err := conn.CloseNow(); err != nil {
			t.Fatal(err)
		}
		awaitDevice("Laptop", false)
		if status, reason, _, err := post("call", browser, request); err != nil || status != http.StatusServiceUnavailable || reason != "device_offline" {
			t.Fatalf("offline desktop call = %d %s, %v", status, reason, err)
		}
		renamed, _, err := dial("Work Laptop", desktop)
		if err != nil {
			t.Fatal(err)
		}
		defer renamed.CloseNow()
		awaitDevice("Work Laptop", true)
		if err := authentication.Revoke(ctx, "Bearer "+desktop); err != nil {
			t.Fatal(err)
		}
		if status, reason, _, err := post("call", browser, request); err != nil || status != http.StatusServiceUnavailable || reason != "device_offline" {
			t.Fatalf("revoked desktop call = %d %s, %v", status, reason, err)
		}
		awaitDevice("Work Laptop", false)
	})
}
