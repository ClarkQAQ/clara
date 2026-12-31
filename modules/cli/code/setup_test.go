//go:build unix

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/internal/selected/settings/code"
)

func TestFirstRunSetup(t *testing.T) {
	for _, env := range []string{"CLARA_CODE_MODEL", "CLARA_CODE_MODEL_PROVIDER", "CLARA_CODE_ENDPOINT", "CLARA_CODE_PROTOCOL", "CLARA_CODE_API_KEY"} {
		t.Setenv(env, "")
	}
	const secret = "setup-fixture-secret"
	const modelID = "test/model.v1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model           string `json:"model"`
			MaxOutputTokens int    `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != modelID || request.MaxOutputTokens != 4096 ||
			r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("configured model request did not use the saved provider and model settings")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: "+`{"id":"setup","choices":[{"index":0,"delta":{"content":"Setup works"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	home, cwd := t.TempDir(), t.TempDir()
	path := filepath.Join(home, "settings.json")
	cancelled := startConfiguredPTY(t, home, "--cwd", cwd)
	cancelled.await(t, 0, "Sign in with Clara Cloud")
	cancelled.send(t, "\x03")
	if err := cancelled.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cancelled setup wrote a configuration: %v", err)
	}

	p := startConfiguredPTY(t, home, "--cwd", cwd)
	p.await(t, 0, "Configure a model provider")
	p.send(t, "\x1b[B\r")
	p.await(t, 0, "Provider ID")
	step := func(keys, next string) {
		t.Helper()
		at := len(p.output())
		p.send(t, keys)
		p.await(t, at, next)
	}
	step("test.gateway\r\r", "API protocol")
	step("\x1b[B\r", "❯ Base URL")
	step("invalid\r", "Enter an HTTP(S) base URL")
	step("\x15"+server.URL+"/v1\r", "API key")
	step(secret, strings.Repeat("*", len(secret)))
	step("\r\x1b[B\r", "❯ Model ID")
	step("\x1b", "API key")
	step("\r", "❯ Model ID")
	step(modelID+"\r\r\r\r", "❯ Context window")
	step("64000\r", "❯ Max output")
	step("-1\r", "Enter a positive token count")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unfinished setup wrote a configuration: %v", err)
	}
	step("\x154096\r\r", "Ready")
	if promptTip(p.output()) == "" {
		t.Fatal("missing prompt tip after setup")
	}
	step("hello\r", "Setup works")
	if strings.Contains(p.output(), secret) {
		t.Fatal("API key appeared in the terminal")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("configuration permissions: %o", info.Mode().Perm())
	}
	t.Setenv("CLARA_CODE_HOME", home)
	config, err := setting.LoadWith(t.Context(), setting.LoadOptions{Cwd: cwd, Root: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if config.ModelProvider != "test.gateway" || config.Models[modelID].ContextWindow != 64000 {
		t.Fatal("provider ID or context window was not saved")
	}
	reopened := startConfiguredPTY(t, home, "--cwd", cwd)
	reopened.await(t, 0, "Ready")
	if strings.Contains(reopened.output(), "First-time setup") {
		t.Fatal("existing configuration started setup again")
	}
}

func TestCatalogCrossEntryPTY(t *testing.T) {
	home, cwd := isolatedCatalog(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/custom/models" {
			t.Errorf("model list path %q", r.URL.Path)
		}
		if r.URL.Query().Has("after") {
			fmt.Fprint(w, `{"data":[{"id":"last"},{"id":"fast"}]}`)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"initial"},{"id":"fast"},{"id":"middle"}],"has_more":true,"last_id":"middle"}`)
	}))
	defer server.Close()
	catalogCLI(t, cwd, "provider", "add", "gateway", "--base-url", server.URL+"/custom")
	catalogCLI(t, cwd, "model", "add", "--provider", "gateway", "initial")
	p := startConfiguredPTY(t, home, "--cwd", cwd)
	p.await(t, 0, "Ready")
	step := func(keys, needle string) {
		t.Helper()
		at := len(p.output())
		p.send(t, keys)
		p.await(t, at, needle)
	}
	step("/provider\r", "[Global]")
	step("\t", "[Project]")
	step("\x1b", "Ready")
	step("/model fetch --provider gateway --project\r", "[ ] last")
	p.await(t, 0, "[–] initial · configured")
	step(" ", "[x] fast · duplicate")
	step("last ", "Enter Add (2)")
	step("\r", "Saved gateway")
	got := catalogCLI(t, cwd, "model", "list", "--project")
	if strings.Contains(got, "middle") || !strings.Contains(got, "last") || !strings.Contains(got, "fast") || !strings.Contains(got, "initial\tinitial\t\tdefault") {
		t.Fatal(got)
	}
	if other := catalogCLI(t, t.TempDir(), "model", "list", "--project"); strings.Contains(other, "last") {
		t.Fatal("wrong project", other)
	}
	catalogCLI(t, cwd, "model", "edit", "last", "--provider", "gateway", "--project", "--name", "Last mapping", "--id", "new-remote")
	step("/model\r", "Last mapping")
	step("\x1b", "Ready")
	step("/model set last low\r", "Current session only")
	step("\r", "last low · gateway")
	step("/model remove last --provider gateway --project\r", "Replace with another model")
	step("\r", "Replace with")
	step("\r", "Saved gateway")
	step("/status\r", "Model  fast")
	step("/model remove fast --provider gateway --project\r", "Remove without replacement")
	step("\x1b[B\r", "Choose a model with /model")
	step("/model set initial\r", "Current session only")
	step("\r", "initial")
}

func TestCatalogFirstBatchPTY(t *testing.T) {
	home, cwd := isolatedCatalog(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"first"},{"id":"second"}]}`)
	}))
	defer server.Close()
	catalogCLI(t, cwd, "provider", "add", "gateway", "--base-url", server.URL)
	p := startConfiguredPTY(t, home, "--cwd", cwd)
	p.await(t, 0, "Configure a model provider")
	p.send(t, "\x1b[B\r")
	p.await(t, 0, "❯ gateway")
	p.send(t, "\r\r")
	p.await(t, 0, "[ ] second")
	p.send(t, " \x1b[B \r")
	p.await(t, 0, "Select default model")
	if _, err := os.Stat(filepath.Join(home, "settings.json")); !os.IsNotExist(err) {
		t.Fatal("published before confirmation")
	}
	p.send(t, "\x1b[B\r")
	p.await(t, 0, "Ready")
	if got := catalogCLI(t, cwd, "model", "list"); !strings.Contains(got, "second\tsecond\t\tdefault") {
		t.Fatal(got)
	}
}
