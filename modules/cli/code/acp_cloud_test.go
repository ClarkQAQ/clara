package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/internal/selected/devices/code"
	wire "clara/pkg/appwire"
	sdk "github.com/coder/acp-go-sdk"
)

func TestACPCloudAuthenticationAndDefaults(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	home, cwd := t.TempDir(), t.TempDir()
	var lists, logouts, tokens atomic.Int32
	var removed atomic.Bool
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/desktop/status":
			fmt.Fprintf(w, `{"version":%d}`, wire.DesktopVersion)
			return
		case "/api/desktop/device/code":
			fmt.Fprint(w, `{"device_code":"private","user_code":"ACPT-CODE","verification_uri":"/verify","interval":1,"expires_in":30}`)
			return
		case "/api/desktop/token":
			tokens.Add(1)
			fmt.Fprint(w, `{"account_id":"acct","token":"acp-shared-session"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer acp-shared-session" {
			t.Error("ACP did not use the shared login")
		}
		switch r.URL.Path {
		case "/api/desktop/tools":
			fmt.Fprint(w, `{}`)
		case "/api/desktop/models":
			if lists.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			extra := `,{"level":"low","display_name":"Light"}`
			if removed.Load() {
				extra = ""
			}
			fmt.Fprintf(w, `{"default_alias":"coding","models":[{"alias":"coding","context_window":128000,"max_output_tokens":16000,"modalities":["text","image"],"reasoning_levels":[{"level":"high","display_name":"Deep"}%s]},{"alias":"test/a:b","modalities":["text"]}]}`, extra)
		case "/api/desktop/logout":
			logouts.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer cloud.Close()
	cmd := exec.CommandContext(ctx, os.Args[0], "acp", "--cwd", cwd)
	cmd.Env = append(os.Environ(), childEnv+"=1", "CLARA_CODE_HOME="+home, "CLARA_CODE_MODEL=", "CLARA_CODE_MODEL_PROVIDER=", "CLARA_CODE_ENDPOINT=", "CLARA_CODE_API_KEY=", "CLARA_CODE_PROTOCOL=", "PATH=")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close(); cancel(); _ = cmd.Wait() }()
	client := sdk.NewClientSideConnection(acpContextClient{}, stdin, stdout)
	init, err := client.Initialize(ctx, sdk.InitializeRequest{ProtocolVersion: sdk.ProtocolVersionNumber, ClientCapabilities: sdk.ClientCapabilities{Meta: map[string]any{wire.Capability: wire.Version}}})
	if err != nil || len(init.AuthMethods) != 1 || init.AuthMethods[0].Agent == nil || init.AuthMethods[0].Agent.Id != "clara-cloud" || init.AgentCapabilities.Auth.Logout == nil {
		t.Fatalf("authentication capabilities: %+v %v", init, err)
	}
	request := sdk.NewSessionRequest{Cwd: cwd, McpServers: []sdk.McpServer{}}
	_, err = client.NewSession(ctx, request)
	requireACPCode(t, err, -32000)
	_, err = client.Authenticate(ctx, sdk.AuthenticateRequest{MethodId: "unknown"})
	requireACPCode(t, err, -32602)
	if _, err := client.Authenticate(ctx, sdk.AuthenticateRequest{MethodId: "clara-cloud"}); err == nil || !strings.Contains(err.Error(), "clara-code login") {
		t.Fatalf("missing address advice: %v", err)
	}
	auth := sdk.AuthenticateRequest{MethodId: "clara-cloud", Meta: map[string]any{wire.Namespace + "instance": cloud.URL, wire.Namespace + "method": deviceagent.Browser}}
	finished := make(chan error, 1)
	go func() {
		authResult, err := client.Authenticate(ctx, auth)
		if err == nil && authResult.Meta[wire.Namespace+"cloudError"] == nil {
			err = errors.New("missing catalog warning for a successful login and unavailable catalog")
		}
		finished <- err
	}()
	scanner := bufio.NewScanner(stderr)
	link := regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+/[a-zA-Z0-9_-]+`)
	address := ""
	for scanner.Scan() {
		if address = link.FindString(scanner.Text()); address != "" {
			break
		}
	}
	if address == "" {
		t.Fatal("missing sign-in link on stderr")
	}
	approveCloudLogin(t, ctx, address, cloud.URL)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	login, err := deviceagent.ReadSession(home)
	if err != nil || login.Token != "acp-shared-session" {
		t.Fatal("shared login not persisted", err)
	}
	if _, err := client.Authenticate(ctx, auth); err != nil || tokens.Load() != 1 {
		t.Fatal("existing login was not reused", err)
	}
	s, err := client.NewSession(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	req := wire.Request{SessionID: string(s.SessionId)}
	get := func() wire.Options {
		t.Helper()
		data, err := client.CallExtension(ctx, wire.Prefix+"config/get", req)
		var opt wire.Options
		if err != nil || json.Unmarshal(data, &opt) != nil {
			t.Fatalf("config/get: %v %s", err, data)
		}
		return opt
	}
	opt := get()
	if lists.Load() != 4 || !opt.CloudLoggedIn || opt.CloudProvider != "clara-cloud" || len(opt.Models) != 2 || opt.Models[0].ContextWindow != 128000 || opt.Models[0].MaxOutputTokens != 16000 || !opt.Models[0].Images || opt.Models[0].ReasoningLabels["high"] != "Deep" || opt.Selection.Model != "coding" {
		t.Fatalf("catalog %+v, requests %d", opt, lists.Load())
	}
	set := func(id sdk.SessionConfigId, v sdk.SessionConfigValueId) {
		t.Helper()
		if _, err := client.SetSessionConfigOption(ctx, sdk.SetSessionConfigOptionRequest{ValueId: &sdk.SetSessionConfigOptionValueId{SessionId: s.SessionId, ConfigId: id, Value: v}}); err != nil {
			t.Fatal(err)
		}
	}
	var model sdk.SessionConfigValueId
	for _, item := range s.ConfigOptions {
		if item.Select.Id == "model" {
			for _, o := range *item.Select.Options.Ungrouped {
				if o.Meta[wire.Namespace+"model"] == "test/a:b" {
					model = o.Value
				}
			}
		}
	}
	if model == "" {
		t.Fatal("missing model alias metadata")
	}
	set("agent_effort", "effort:high")
	set("agent_effort", "effort:high")
	set("plan_effort", "effort:low")
	removed.Store(true)
	if current := get(); !current.Selection.PlanModelDefault || current.Selection.Effort != "high" || current.CloudWarning == "" {
		t.Fatalf("missing Plan fallback: %+v", current)
	}
	set("agent_effort", "default")
	if current := get(); !current.Selection.PlanModelDefault || current.CloudWarning != "" {
		t.Fatalf("Agent selection changed Plan or repeated warning: %+v", current)
	}
	set("plan_effort", "default")
	if get().Selection.PlanModelDefault {
		t.Fatal("Plan inheritance was not restored")
	}
	set("agent_effort", "swarm")
	set("model", model)
	if current := get().Selection; current.RuntimeMode != "swarm" || current.Model != "test/a:b" {
		t.Fatalf("swarm selection lost on model switch: %+v", current)
	}
	path := filepath.Join(home, "settings.json")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("standard session selection changed settings", err)
	}
	if _, err := client.CallExtension(ctx, wire.Prefix+"config/save", req); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "test/a:b") || !strings.Contains(string(data), "swarm") || strings.Contains(string(data), "acp-shared-session") {
		t.Fatalf("saved selection: %s %v", data, err)
	}
	if _, err := client.Logout(ctx, sdk.LogoutRequest{}); err != nil {
		t.Fatal(err)
	}
	if opt = get(); opt.CloudLoggedIn || len(opt.Models) != 0 || logouts.Load() != 1 || opt.Selection.Model != "test/a:b" {
		t.Fatalf("options after logout: %+v", opt)
	}
	_, err = client.Prompt(ctx, sdk.PromptRequest{SessionId: s.SessionId, Prompt: []sdk.ContentBlock{sdk.TextBlock("offline")}})
	requireACPCode(t, err, -32000)
	auth.Meta = map[string]any{wire.Namespace + "method": deviceagent.DeviceCode}
	if _, err := client.Authenticate(ctx, auth); err != nil || tokens.Load() != 2 {
		t.Fatal("ACP device login using saved origin", err)
	}
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "ACPT-CODE") {
			break
		}
	}
	if !strings.Contains(scanner.Text(), "ACPT-CODE") || strings.Contains(scanner.Text(), "private") || !get().CloudLoggedIn {
		t.Fatal("missing device code on stderr or ACP session not refreshed")
	}
}
