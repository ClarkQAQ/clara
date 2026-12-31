//go:build unix

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"clara/internal/selected/devices/code"
	"clara/pkg/appwire"
)

func cloudPTYHome(t *testing.T) (string, string) {
	t.Helper()
	for _, key := range []string{"MODEL_PROVIDER", "MODEL", "ENDPOINT", "PROTOCOL", "API_KEY", "EFFORT", "MODEL_REASONING_EFFORT", "PLAN_MODE_REASONING_EFFORT"} {
		t.Setenv("CLARA_CODE_"+key, "")
	}
	t.Setenv("NO_COLOR", "1")
	t.Setenv("SSH_TTY", "")
	t.Setenv("SSH_CLIENT", "")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("DISPLAY", ":0")
	t.Setenv("WAYLAND_DISPLAY", "")
	return t.TempDir(), t.TempDir()
}

func TestCloudFirstRunPTY(t *testing.T) {
	home, cwd := cloudPTYHome(t)
	t.Setenv("PATH", "")
	var tokens, reads, logouts atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/desktop/status", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"version":%d}`, appwire.DesktopVersion)
	})
	mux.HandleFunc("POST /api/desktop/token", func(w http.ResponseWriter, r *http.Request) {
		tokens.Add(1)
		io.WriteString(w, `{"account_id":"a","token":"cloud-fixture"}`)
	})
	mux.HandleFunc("GET /api/desktop/tools", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) })
	mux.HandleFunc("GET /api/desktop/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cloud-fixture" {
			t.Error("missing Cloud authorization")
		}
		if reads.Add(1) == 1 {
			io.WriteString(w, `{"models":[]}`)
			return
		}
		io.WriteString(w, `{"default_alias":"coding","models":[{"alias":"coding","context_window":128000,"max_output_tokens":16000}]}`)
	})
	mux.HandleFunc("POST /api/desktop/logout", func(w http.ResponseWriter, r *http.Request) {
		logouts.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to %s", r.URL)
		http.NotFound(w, r)
	})
	cloud := httptest.NewServer(mux)
	defer cloud.Close()
	p := startConfiguredPTY(t, home, "--cwd", cwd)
	p.await(t, 0, "Sign in with Clara Cloud")
	p.send(t, "\r")
	p.await(t, 0, "❯ Browser")
	mark := len(p.output())
	p.send(t, "\x03")
	p.await(t, mark, "Sign in with Clara Cloud")
	mark = len(p.output())
	p.send(t, "\r")
	p.await(t, mark, "❯ Browser")
	p.send(t, cloud.URL+"\r")
	p.await(t, mark, "Open this link")
	address := regexp.MustCompile(`http://127\.0\.0\.1:\d+/[A-Za-z0-9_-]+`).FindString(p.output()[mark:])
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	target, err := resp.Location()
	if err != nil || !strings.HasPrefix(target.String(), cloud.URL+"/desktop/authorize?") {
		t.Fatal("unexpected authorization page", target, err)
	}
	q := target.Query()
	callback := q.Get("redirect_uri") + "?state=" + q.Get("state") + "&code=approved"
	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, callback, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	p.await(t, mark, "no Clara Cloud models available")
	mark = len(p.output())
	p.send(t, "/cloud login\r")
	p.await(t, mark, cloud.URL)
	p.send(t, "\r")
	p.await(t, mark, "Signed in to "+cloud.URL)
	p.send(t, "/status\r")
	p.await(t, mark, "Cloud context window  128000")
	p.await(t, mark, "coding · clara-cloud")
	mark = len(p.output())
	p.send(t, "/model\r")
	p.await(t, mark, "Select model · clara-cloud · Clara Cloud · "+strings.TrimPrefix(cloud.URL, "http://"))
	p.send(t, "\x03")
	p.await(t, mark, "Ready")
	p.send(t, "/cloud logout\r")
	p.await(t, mark, "Signed out of Clara Cloud")
	if tokens.Load() != 1 || reads.Load() != 3 || logouts.Load() != 1 || strings.Contains(p.output(), "cloud-fixture") {
		t.Fatalf("unexpected login flow: tokens=%d, catalogs=%d, sign-outs=%d", tokens.Load(), reads.Load(), logouts.Load())
	}
	if _, err := os.Stat(filepath.Join(home, "settings.json")); !os.IsNotExist(err) {
		t.Fatal("sign-in created a local model provider")
	}
}

func TestCloudModelSelectionPTY(t *testing.T) {
	home, cwd := cloudPTYHome(t)
	var catalogs atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/desktop/tools" {
			io.WriteString(w, `{}`)
			return
		}
		if r.URL.Path != "/api/desktop/models" || r.Header.Get("Authorization") != "Bearer shared-token" {
			t.Errorf("unexpected Cloud request to %s", r.URL)
		}
		catalogs.Add(1)
		io.WriteString(w, `{"default_alias":"test/model:v1","models":[{"alias":"test/model:v1","display_name":"Cloud model","reasoning_levels":[{"level":"high","display_name":"深入思考"}]}]}`)
	}))
	defer cloud.Close()
	login, err := json.Marshal(deviceagent.Session{Device: "device", Account: "a", Token: "shared-token", Instance: cloud.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "cloud.json"), login, 0600); err != nil {
		t.Fatal(err)
	}
	const initial = `{"model_provider":"clara-cloud","model":"test/model:v1"}`
	if err := os.WriteFile(filepath.Join(home, "models.json"), []byte(`{"providers":{"clara-cloud":{"name":"Local","base_url":"http://127.0.0.1:1234/v1","models":{"test/model:v1":{"id":"deployment"}}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "settings.json")
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	p := startConfiguredPTY(t, home, "--cwd", cwd)
	step := func(keys, want string) {
		t.Helper()
		at := len(p.output())
		if keys != "" {
			p.send(t, keys)
		}
		p.await(t, at, want)
	}
	step("", "Ready")
	step("/model\r", "Clara Cloud · "+strings.TrimPrefix(cloud.URL, "http://"))
	step("\x1b[H\r", "Cloud model · test/model:v1")
	step("\x1b", "Select provider")
	step("\r", "Cloud model · test/model:v1")
	step("\r", "深入思考 · high")
	step("2", "Plan (2/2)")
	step("1", "Save model selection")
	step("\x03", "Ready")
	if body, err := os.ReadFile(path); err != nil || string(body) != initial {
		t.Fatal("canceled selection modified user file", err)
	}
	step("/model set --provider @clara-cloud test/model:v1 high\r", "Save model selection")
	step("\x1b[B\r", "User default saved")
	step("/new\r", "test/model:v1 · @clara-cloud")
	step("/status\r", "Plan effort  high")
	step("/model set --provider clara-cloud test/model:v1 low\r", "Save model selection")
	step("\r", "test/model:v1 low · clara-cloud")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal(raw, &saved); err != nil || saved["model_provider"] != "@clara-cloud" || saved["model"] != "test/model:v1" || saved["plan_mode_reasoning_effort"] != "high" || strings.Contains(string(raw), "shared-token") {
		t.Fatalf("unexpected defaults: %s, %v", raw, err)
	}
	if catalogs.Load() != 4 {
		t.Fatalf("unexpected catalog fetch count %d", catalogs.Load())
	}
}

func TestModelSelectionScopePTY(t *testing.T) {
	home, cwd := cloudPTYHome(t)
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"model_provider":"gateway","model":"one"}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "models.json")
	const user = `{"providers":{"gateway":{"base_url":"http://127.0.0.1:1234/v1","models":{"one":{"id":"first"},"two":{"id":"second"}}}}}`
	if err := os.WriteFile(path, []byte(user), 0600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(cwd, ".clara", "models.json")
	if err := os.Mkdir(filepath.Dir(project), 0700); err != nil {
		t.Fatal(err)
	}
	const override = `{"providers":{"gateway":{"models":{"one":{"id":"override"}}}}}`
	if err := os.WriteFile(project, []byte(override), 0600); err != nil {
		t.Fatal(err)
	}
	p := startConfiguredPTY(t, home, "--cwd", cwd)
	p.await(t, 0, "Ready")
	p.send(t, "/model set one low\r")
	p.await(t, 0, "Set as user default (unavailable)")
	p.await(t, 0, "user configuration maps this model to another ID")
	p.send(t, "\r")
	p.await(t, 0, "one low · gateway")
	mark := len(p.output())
	p.send(t, "/model set two high\r")
	p.await(t, mark, "Set as user default")
	changed := strings.Replace(user, "second", "different", 1)
	if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	p.send(t, "\x1b[B\r")
	p.await(t, mark, "session updated, user default not saved")
	p.send(t, "/status\r")
	p.await(t, mark, "Model  two")
	p.await(t, mark, "Plan effort  high")
	for file, want := range map[string]string{path: changed, project: override} {
		if raw, err := os.ReadFile(file); err != nil || string(raw) != want {
			t.Fatal("overwrote configuration", file, err)
		}
	}
}

func TestCloudLoginMethodPTY(t *testing.T) {
	for _, tc := range []struct{ name, command, ssh, method string }{
		{"desktop", "login", "", "Browser"},
		{"SSH", "login", "SSH_CLIENT", "Device code"},
		{"connector", "device", "SSH_TTY", "Device code"},
		{"headless Linux", "login", "", "Device code"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, _ := cloudPTYHome(t)
			if tc.name == "headless Linux" {
				if runtime.GOOS != "linux" {
					t.Skip("requires Linux PTY")
				}
				t.Setenv("DISPLAY", "")
			}
			if tc.ssh != "" {
				t.Setenv(tc.ssh, "fixture")
			}
			t.Setenv("PATH", "")
			raw, _ := json.Marshal(deviceagent.Session{Instance: "https://saved.test", Device: "id"})
			if err := os.WriteFile(filepath.Join(home, "cloud.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{tc.command}
			want := "https://saved.test"
			if tc.name == "SSH" {
				want = "https://arg.test"
				args = append(args, want)
			}
			p := startConfiguredPTY(t, home, args...)
			p.await(t, 0, "❯ "+tc.method)
			p.await(t, 0, want)
			mark := len(p.output())
			p.send(t, "\x15cloud.test\x1b[B")
			other := "Browser"
			if tc.method == other {
				other = "Device code"
			}
			p.await(t, mark, "❯ "+other)
			p.await(t, mark, "cloud.test")
			p.send(t, "\x1b")
			p.await(t, mark, "\x1b[?2004l")
		})
	}
}

func TestChooseDeviceCodePTY(t *testing.T) {
	home, cwd := cloudPTYHome(t)
	t.Setenv("PATH", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/desktop/device/code" {
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"device_code":"poll-only","user_code":"TEST-CODE","verification_uri":"/verify","expires_in":300}`)
	}))
	defer server.Close()
	p := startConfiguredPTY(t, home, "--cwd", cwd)
	p.await(t, 0, "Sign in with Clara Cloud")
	p.send(t, "\r")
	p.await(t, 0, "❯ Browser")
	p.send(t, server.URL+"\x1b[A")
	p.await(t, 0, "❯ Device code")
	p.send(t, "\r")
	p.await(t, 0, "Code: TEST-CODE")
	if strings.Contains(p.output(), "poll-only") {
		t.Fatal("exposed polling credential")
	}
	mark := len(p.output())
	p.send(t, "\x1b")
	p.await(t, mark, "Sign in with Clara Cloud")
}
