package cli

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/selected/devices/code"
	"clara/pkg/appwire"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestCloudEntrypoints(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "clara-code.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../../cmd/clara-code")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "settings.json"), []byte("invalid = ["), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary, append(args, "--cwd", filepath.Join(home, "missing"))...)
		cmd.Env = append(os.Environ(), "CLARA_CODE_HOME="+home, "PATH=", "SSH_CONNECTION=fixture")
		return cmd
	}
	for _, action := range []string{"login", "device"} {
		if data, err := command(action).CombinedOutput(); err == nil || !bytes.Contains(data, []byte("clara-code login <CLOUD_ORIGIN>")) {
			t.Fatalf("noninteractive %s: %v %s", action, err, data)
		}
	}
	var checks, tokens, catalogs, devices, logouts atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/desktop/status", func(w http.ResponseWriter, r *http.Request) {
		checks.Add(1)
		fmt.Fprintf(w, `{"version":%d}`, appwire.DesktopVersion)
	})
	mux.HandleFunc("POST /api/desktop/token", func(w http.ResponseWriter, r *http.Request) {
		tokens.Add(1)
		io.WriteString(w, `{"account_id":"user","token":"shared-token"}`)
	})
	checkToken := func(r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer shared-token" {
			t.Errorf("wrong credential on %s", r.URL.Path)
		}
	}
	mux.HandleFunc("GET /api/desktop/models", func(w http.ResponseWriter, r *http.Request) {
		checkToken(r)
		if catalogs.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, `{"models":[]}`)
	})
	mux.HandleFunc("GET /api/desktop/connect", func(w http.ResponseWriter, r *http.Request) {
		devices.Add(1)
		checkToken(r)
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		var hello appwire.DesktopHello
		if err := wsjson.Read(r.Context(), conn, &hello); err != nil || hello.Home == "" {
			t.Errorf("device greeting: %v", err)
			return
		}
		if err := wsjson.Write(r.Context(), conn, appwire.DesktopRequest{Method: "state", Enabled: true}); err != nil {
			t.Error(err)
			return
		}
		<-conn.CloseRead(r.Context()).Done()
	})
	mux.HandleFunc("POST /api/desktop/logout", func(w http.ResponseWriter, r *http.Request) {
		checkToken(r)
		logouts.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	cloud := httptest.NewServer(mux)
	defer cloud.Close()

	mux.HandleFunc("POST /api/desktop/device/code", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"device_code":"poll-only","user_code":"TEST-CODE","verification_uri":"/verify","interval":1,"expires_in":30}`)
	})
	first := command("login", "--method", "browser", cloud.URL)
	stderr, err := first.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	first.Stdout = &output
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stderr)
	line, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line, "http://127.0.0.1:") {
		t.Fatalf("missing manual login link: %q, %v", line, err)
	}
	second := command("login")
	var other bytes.Buffer
	second.Stdout = &other
	second.Stderr = &other
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}

	address := strings.Fields(line)
	approveCloudLogin(t, ctx, address[len(address)-1], cloud.URL)
	details, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Wait(); err != nil {
		t.Fatalf("login: %v, %s", err, details)
	}
	if err := second.Wait(); err != nil {
		t.Fatalf("concurrent login: %v, %s", err, other.String())
	}
	all := output.String() + string(details) + other.String()
	if strings.Count(all, "Signed in to "+cloud.URL) != 2 || strings.Contains(all, "shared-token") || !strings.Contains(all, "catalog unavailable") || !strings.Contains(all, "No Cloud models available") {
		t.Fatalf("login output: %q", all)
	}
	if checks.Load() != 1 || tokens.Load() != 1 || catalogs.Load() != 2 || devices.Load() != 0 {
		t.Fatalf("login performed %d checks, %d exchanges, %d catalog reads, %d connections", checks.Load(), tokens.Load(), catalogs.Load(), devices.Load())
	}

	startDevice := func() func() {
		t.Helper()
		device := command("device")
		stream, err := device.StderrPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := device.Start(); err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(stream)
		for _, want := range []string{"Connecting", "Connected"} {
			if !scanner.Scan() || scanner.Text() != want {
				t.Fatalf("device expected %s, got %q, %v", want, scanner.Text(), scanner.Err())
			}
		}
		if data, err := command("device").CombinedOutput(); err == nil || !bytes.Contains(data, []byte("already running")) {
			t.Fatalf("second device: %v, %s", err, data)
		}
		return func() {
			t.Helper()
			if runtime.GOOS != "windows" && logouts.Load() == 0 {
				if err := device.Process.Signal(os.Interrupt); err != nil {
					t.Fatal(err)
				}
			}
			if !scanner.Scan() || scanner.Text() != "Disconnected" {
				t.Fatalf("disconnect: %q, %v", scanner.Text(), scanner.Err())
			}
			if err := device.Wait(); err != nil {
				t.Fatal(err)
			}
		}
	}
	stop := startDevice()
	if runtime.GOOS != "windows" {
		stop()
		if state, err := deviceagent.ReadSession(home); err != nil || state.Token != "shared-token" || logouts.Load() != 0 {
			t.Fatalf("interrupt lost login: %v", err)
		}
		stop = startDevice()
	}
	if data, err := command("logout").CombinedOutput(); err != nil || !bytes.Contains(data, []byte("Signed out")) {
		t.Fatalf("logout: %v, %s", err, data)
	}
	stop()
	if state, err := deviceagent.ReadSession(home); err != nil || state.Token != "" || logouts.Load() != 1 || tokens.Load() != 1 || catalogs.Load() != 2 {
		t.Fatalf("unexpected state after logout: %v", err)
	}
	data, err := command("login").CombinedOutput()
	if err != nil || !bytes.Contains(data, []byte("TEST-CODE")) || !bytes.Contains(data, []byte(cloud.URL+"/verify")) || bytes.Contains(data, []byte("poll-only")) ||
		tokens.Load() != 2 || checks.Load() != 1 || catalogs.Load() != 3 {
		t.Fatalf("SSH login using retained address: %v %s", err, data)
	}
}

func TestCloudCommandArguments(t *testing.T) {
	got, err := parse([]string{"--demo=false", "login", "-config", "x=y", "--", "--demo"}, io.Discard)
	if err != nil || got.command != "login" || got.login.Instance != "--demo" || got.demo || len(got.overrides) != 1 || got.overrides[0] != "x=y" {
		t.Fatalf("login arguments: %+v, %v", got, err)
	}
	for _, args := range [][]string{{"--device"}, {"acp", "device"}, {"device", "resume"}, {"login", "a", "b"}, {"logout", "a"}, {"acp", "--method", "browser"}, {"logout", "--method", "device-code"}} {
		if _, err := parse(args, io.Discard); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
}

func approveCloudLogin(t *testing.T, ctx context.Context, start, origin string) {
	t.Helper()
	open := func(address string, status int) string {
		t.Helper()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			t.Fatal(err)
		}
		client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Fatal(response.Status)
		}
		return response.Header.Get("Location")
	}
	target, err := url.Parse(open(start, http.StatusSeeOther))
	if err != nil || !strings.HasPrefix(target.String(), origin+"/desktop/authorize?") {
		t.Fatalf("unexpected authorizer: %v, %v", target, err)
	}
	q := target.Query()
	open(q.Get("redirect_uri")+"?state="+q.Get("state")+"&code=approved", http.StatusOK)
}
