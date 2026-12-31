package deviceagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type grantTransport func(*http.Request) (*http.Response, error)

func (f grantTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

const authorizationFixture = `{"device_code":"poll-only","user_code":"TEST-CODE","verification_uri":"/verify","verification_uri_complete":"/verify?user_code=TEST-CODE","expires_in":60,"interval":2}`

func TestDevicePolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var polls int
		start := time.Now()
		times := []int{2, 4, 11, 25, 32}
		orig := cloudHTTP
		defer func() { cloudHTTP = orig }()
		cloudHTTP = &http.Client{Transport: grantTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPost {
				t.Fatal(r.Method)
			}
			res := func(code int, body string) (*http.Response, error) {
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			switch r.URL.Path {
			case "/api/desktop/device/code":
				return res(200, authorizationFixture)
			case "/api/desktop/token":
				var body map[string]string
				defer r.Body.Close()
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["device_code"] != "poll-only" || body["device_id"] == "" || body["code_verifier"] != "" {
					t.Fatal("wrong token exchange")
				}
				if elapsed := time.Since(start); polls >= len(times) || elapsed != time.Duration(times[polls])*time.Second {
					t.Fatalf("poll %d at %v", polls, elapsed)
				}
				polls++
				switch polls {
				case 1, 4:
					return res(400, `{"error":"authorization_pending"}`)
				case 2:
					return res(400, `{"error":"slow_down"}`)
				case 3:
					return nil, io.ErrUnexpectedEOF
				default:
					return res(200, `{"account_id":"user","token":"token"}`)
				}
			default:
				t.Fatal(r.URL.Path)
				return nil, nil
			}
		})}
		const instance = "https://cloud.test"
		home := t.TempDir()
		var shown LoginLink
		session, err := Login(t.Context(), home, LoginOptions{Instance: instance, Method: DeviceCode, Show: func(link LoginLink) { shown = link }})
		if err != nil || session.Token != "token" || polls != len(times) {
			t.Fatalf("device login: %v, %d polls", err, polls)
		}
		if shown.URL != instance+"/verify?user_code=TEST-CODE" || shown.VerificationURI != instance+"/verify" || shown.UserCode != "TEST-CODE" || strings.Contains(shown.Message(), "poll-only") {
			t.Fatal("wrong verification instructions")
		}
		if saved, err := ReadSession(home); err != nil || saved != session {
			t.Fatal("login not saved", err)
		}
	})
}

func TestDeviceGrantFailurePreservesLogin(t *testing.T) {
	home, current := storeFixture(t, "https://old.test")
	const instance = "https://new.test"
	for _, tc := range []struct {
		name string
		want error
	}{
		{"access_denied", errDenied}, {"expired_token", errExpired}, {"expiry", errExpired},
		{"timeout", context.DeadlineExceeded}, {"cancel", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.name == "timeout" {
					ctx = WithTimeouts(ctx, Timeouts{Login: time.Second})
				}
				orig := cloudHTTP
				defer func() { cloudHTTP = orig }()
				cloudHTTP = &http.Client{Transport: grantTransport(func(r *http.Request) (*http.Response, error) {
					status, body := 200, authorizationFixture
					switch r.URL.Path {
					case "/api/desktop/device/code":
						if tc.name == "expiry" {
							body = strings.Replace(body, `"expires_in":60`, `"expires_in":1`, 1)
						}
					case "/api/desktop/token":
						r.Body.Close()
						if tc.name == "cancel" {
							cancel()
							body = `{"account_id":"a","token":"late"}`
						} else {
							status, body = 400, fmt.Sprintf(`{"error":%q}`, tc.name)
						}
					default:
						t.Fatal(r.URL.Path)
					}
					return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
				})}
				if _, err := Login(ctx, home, LoginOptions{Instance: instance, Method: DeviceCode}); !errors.Is(err, tc.want) {
					t.Fatalf("want %v, got %v", tc.want, err)
				}
				if saved, err := ReadSession(home); err != nil || saved != current {
					t.Fatal("existing login changed", err)
				}
				if next, err := Login(t.Context(), home, LoginOptions{}); err != nil || next != current {
					t.Fatal("login lock not released", err)
				}
			})
		})
	}
}

func TestTrayDeviceGrantReopen(t *testing.T) {
	t.Setenv("PATH", "")
	cloud, exchanged, _ := loginFixture(t, "tray")
	cloud.Config.Handler.(*http.ServeMux).HandleFunc("POST /api/desktop/device/code", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, authorizationFixture)
	})
	start, done := startLogin(t, t.Context(), t.TempDir(), "")
	form := url.Values{"instance": {cloud.URL}, "method": {DeviceCode}}
	first := visit(t, start, form, 200)
	if !strings.Contains(first, "TEST-CODE") || !strings.Contains(first, cloud.URL+"/verify?user_code=") || strings.Contains(first, "poll-only") || first != visit(t, start, nil, 200) {
		t.Fatal("could not reopen device code")
	}
	if login := receive(t, done); login.err != nil || login.session.Token != "tray" || receive(t, exchanged)["device_code"] != "poll-only" {
		t.Fatal("tray login failed", login.err)
	}
}

func TestRecommendedMethod(t *testing.T) {
	for _, key := range []string{"SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT", "DISPLAY", "WAYLAND_DISPLAY"} {
		t.Setenv(key, "")
	}
	if recommendedMethod("linux") != DeviceCode || recommendedMethod("darwin") != Browser || recommendedMethod("windows") != Browser {
		t.Fatal("wrong login method without display variables")
	}
	for _, key := range []string{"DISPLAY", "WAYLAND_DISPLAY"} {
		t.Setenv(key, ":0")
		if recommendedMethod("linux") != Browser {
			t.Fatalf("%s should prefer browser", key)
		}
		t.Setenv(key, "")
	}
	t.Setenv("DISPLAY", ":0")
	for _, key := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		t.Setenv(key, "ssh")
		if !SSH() || RecommendedMethod() != DeviceCode {
			t.Fatalf("%s should prefer device code", key)
		}
		t.Setenv(key, "")
	}
}
