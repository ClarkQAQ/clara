package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara/internal/selected/settings/code"
	wire "clara/pkg/appwire"
	sdk "github.com/coder/acp-go-sdk"
)

func isolatedCatalog(t *testing.T) (string, string) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	for _, key := range []string{"MODEL", "ENDPOINT", "API_KEY", "PROTOCOL", "MODEL_PROVIDER", "EFFORT", "MODEL_REASONING_EFFORT", "PLAN_MODE_REASONING_EFFORT"} {
		t.Setenv("CLARA_CODE_"+key, "")
	}
	return home, cwd
}

func catalogCLI(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	err = Run(t.Context(), append([]string{"--cwd", cwd}, args...), os.Stdin, output, os.Stderr, "test")
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	raw, err := os.ReadFile(output.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCatalogCLI(t *testing.T) {
	home, cwd := isolatedCatalog(t)
	other := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer hidden" {
			t.Error("bad discovery request")
		}
		fmt.Fprint(w, `{"data":[{"id":"coding"},{"id":"fast"},{"id":"new"}]}`)
	}))
	defer server.Close()
	bad := func(args ...string) {
		t.Helper()
		out, err := os.CreateTemp(t.TempDir(), "output")
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		if err := Run(t.Context(), append(args, "--cwd", cwd), os.Stdin, out, os.Stderr, "test"); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	bad("provider", "add", "no-url")
	catalogCLI(t, cwd, "provider", "add", "gateway", "--base-url", server.URL+"/v1", "--protocol", "responses", "--api-key", "hidden")
	bad("model", "add", "coding", "fast", "--provider", "gateway")
	bad("model", "add", "coding", "fast", "--default", "other")
	bad("model", "edit", "unknown", "--id", "x")
	if _, err := os.Stat(filepath.Join(home, "settings.json")); !os.IsNotExist(err) {
		t.Fatal("configuration partially published")
	}
	catalogCLI(t, cwd, "model", "add", "--provider", "gateway", "coding", "fast", "--default", "coding")
	if got := catalogCLI(t, cwd, "model", "fetch", "--provider", "gateway"); got != "new\n" {
		t.Fatal("fetch did not exclude existing IDs", got)
	}
	catalogCLI(t, cwd, "provider", "edit", "gateway", "--name", "Gateway")
	if info := catalogCLI(t, cwd, "provider", "show", "gateway"); !strings.Contains(info, "Gateway") || strings.Contains(info, "hidden") {
		t.Fatal("bad provider detail", info)
	}
	catalogCLI(t, cwd, "provider", "add", "other", "--base-url", server.URL)
	catalogCLI(t, cwd, "model", "add", "--provider", "other", "coding", "--id", "alternate")
	catalogCLI(t, cwd, "model", "add", "--provider", "gateway", "new")
	catalogCLI(t, cwd, "model", "edit", "--provider", "gateway", "--project", "coding", "--id", "a/b.c", "--name", "Project", "--context-window", "2048", "--max-output-tokens", "1000")
	if got := catalogCLI(t, other, "model", "show", "coding", "--provider", "gateway", "--project", "--cwd", cwd); !strings.Contains(got, "a/b.c\tProject\tdefault\tcontext_window=2048\tmax_output_tokens=1000") {
		t.Fatal(got)
	}
	if got := catalogCLI(t, other, "model", "list", "--project"); strings.Contains(got, "Project") || !strings.Contains(got, "gateway\tcoding\tcoding\t\tdefault") {
		t.Fatal(got)
	}
	catalogCLI(t, cwd, "model", "remove", "--provider", "gateway", "coding", "--project")
	catalogCLI(t, cwd, "provider", "remove", "gateway", "--replace-provider", "other", "--replace", "coding")
	cfg, err := setting.LoadWith(t.Context(), setting.LoadOptions{Cwd: other})
	if err != nil || cfg.ModelProvider != "other" || cfg.Models["coding"].ID != "alternate" {
		t.Fatal("default replacement", err)
	}
	catalogCLI(t, cwd, "model", "remove", "--provider", "other", "coding")
	cfg, err = setting.LoadWith(t.Context(), setting.LoadOptions{Cwd: other})
	if err != nil || !cfg.NeedsSetup() || cfg.DefaultModel != "" {
		t.Fatal("last removal", err)
	}
}

func TestProjectFirstModel(t *testing.T) {
	home, cwd := isolatedCatalog(t)
	catalogCLI(t, cwd, "provider", "add", "project", "--project", "--base-url", "https://test.invalid")
	catalogCLI(t, cwd, "model", "add", "first", "--provider", "project", "--project")
	if _, err := os.Stat(filepath.Join(home, "settings.json")); !os.IsNotExist(err) {
		t.Fatal("project default escaped scope")
	}
	if got := catalogCLI(t, cwd, "model", "list", "--project"); !strings.Contains(got, "first\tfirst\t\tdefault") {
		t.Fatal(got)
	}
	if got := catalogCLI(t, t.TempDir(), "provider", "list"); got != "" {
		t.Fatal(got)
	}
}

func TestCatalogACP(t *testing.T) {
	_, cwd := isolatedCatalog(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "acp", "--cwd", cwd)
	cmd.Env = append(os.Environ(), childEnv+"=1")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = input.Close(); cancel(); _ = cmd.Wait() }()
	client := sdk.NewClientSideConnection(acpContextClient{}, input, output)
	_, err = client.Initialize(ctx, sdk.InitializeRequest{ProtocolVersion: sdk.ProtocolVersionNumber, ClientCapabilities: sdk.ClientCapabilities{Meta: map[string]any{wire.Capability: wire.Version}}})
	if err != nil {
		t.Fatal(err)
	}
	request := wire.Request{Cwd: cwd, Setup: wire.Setup{ProviderID: "test", BaseURL: "https://test.invalid/v1", WireAPI: "responses", ModelID: "initial"}}
	call := func(method string) wire.Options {
		t.Helper()
		raw, err := client.CallExtension(ctx, wire.Prefix+"config/"+method, request)
		var opt wire.Options
		if err != nil || json.Unmarshal(raw, &opt) != nil {
			t.Fatal(method, err, string(raw))
		}
		return opt
	}
	if opt := call("setup"); opt.Selection.Model != "initial" || opt.NeedsSetup {
		t.Fatal(opt)
	}
	s, err := client.NewSession(ctx, sdk.NewSessionRequest{Cwd: cwd, McpServers: []sdk.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	request = wire.Request{SessionID: string(s.SessionId)}
	catalogCLI(t, cwd, "model", "add", "--provider", "test", "second", "--project", "--name", "Second")
	if got := call("get"); len(got.Models) != 2 || got.Selection.Model != "initial" || got.Models[1].Label != "Second" {
		t.Fatal(got)
	}
	if _, err := client.CallExtension(ctx, wire.Prefix+"config/save", request); err != nil {
		t.Fatal(err)
	}
	if got := catalogCLI(t, cwd, "model", "list"); strings.Contains(got, "second") || !strings.Contains(got, "default") {
		t.Fatal(got)
	}
}
