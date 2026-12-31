package setting

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara/internal/selected/devices/code"
	"clara/pkg/core"
)

func configFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

const exampleConfig = `{"model": "same", "model_provider": "one", "model_reasoning_effort": "low", "plan_mode_reasoning_effort": "high"}`
const exampleProviders = `{
  "providers": {
    "one": {
      "base_url": "http://127.0.0.1:1234/v1",
      "wire_api": "completions",
      "api_key": "secret-fixture",
      "models": {
        "same": {
          "input_modalities": [
            "text",
            "image"
          ],
          "supported_reasoning_levels": [
            "low",
            "high"
          ],
          "default_reasoning_level": "low",
          "context_window": 100000
        }
      }
    },
    "two": {
      "base_url": "http://127.0.0.1:4321/v1",
      "models": {
        "same": {
          "input_modalities": [
            "text"
          ],
          "supported_reasoning_levels": [
            "high"
          ],
          "default_reasoning_level": "high"
        }
      }
    }
  }
}`

func fixtureSettings(t *testing.T, path, body string) {
	t.Helper()
	configFile(t, filepath.Join(filepath.Dir(path), "models.json"), exampleProviders)
	configFile(t, path, body)
}

func withFields(fields string) string {
	return strings.TrimSuffix(exampleConfig, "}") + "," + fields + "}"
}

func TestResourcesUseGlobalAndCurrentDirectory(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	cwd := filepath.Join(root, "web")
	project := filepath.Join(cwd, ".clara")
	configFile(t, filepath.Join(home, "themes", "sky.json"), "{}")
	configFile(t, filepath.Join(home, "prompts", "build.md"), "global")
	configFile(t, filepath.Join(root, ".clara", "prompts", "parent.md"), "parent")
	configFile(t, filepath.Join(project, "prompts", "build.md"), "local")
	configFile(t, filepath.Join(project, "prompts", "notes.txt"), "other")
	configFile(t, filepath.Join(project, "extensions", "sample", "index.js"), "throw Error()")
	configFile(t, filepath.Join(project, "settings.json"), `{"theme":"sky"}`)
	cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: cwd, SkipCloud: true})
	if err != nil {
		t.Fatal(err)
	}
	project = filepath.Join(cfg.Options.Cwd, ".clara")
	if cfg.Theme != "sky" || cfg.Resources["themes"]["sky"] != filepath.Join(home, "themes", "sky.json") ||
		len(cfg.Resources["prompts"]) != 1 || cfg.Resources["prompts"]["build"] != filepath.Join(project, "prompts", "build.md") ||
		cfg.Resources["extensions"]["sample"] != filepath.Join(project, "extensions", "sample") {
		t.Fatalf("wrong resource paths: %v", cfg.Resources)
	}
}

func TestLayeredConfigurationAndRepeatedOverrides(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	cwd := filepath.Join(root, "nested")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLARA_CODE_HOME", home)
	fixtureSettings(t, filepath.Join(home, "settings.json"), exampleConfig)
	configFile(t, filepath.Join(root, ".clara", "settings.json"), `{"tui":{"color":"never","status_line":["model"]}}`)
	configFile(t, filepath.Join(cwd, ".clara", "settings.json"), `{"model_reasoning_effort":"high"}`)
	configFile(t, filepath.Join(cwd, ".clara", "models.json"), `{"providers":{"one":{"api_key":"project-key"}}}`)
	t.Setenv("CLARA_CODE_EFFORT", "low")
	t.Setenv("CLARA_CODE_ENDPOINT", "http://env.invalid/v1")
	cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: cwd, Root: root, Overrides: []string{`model_reasoning_effort="high"`, `model_providers.one.base_url="http://cli.invalid/v1?a=b"`, `tui.status_line=["state","model"]`, `tui.color=always`}})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models["same"].Effort != "high" || cfg.Connection().BaseURL != "http://cli.invalid/v1?a=b" || cfg.TUI.Color != "always" || len(cfg.TUI.StatusLine) != 2 {
		t.Fatalf("layer precedence failed: effort %s, UI %+v", cfg.Models["same"].Effort, cfg.TUI)
	}
	if cfg.Connection().APIKey != "project-key" {
		t.Fatal("project API key did not override global configuration")
	}
	cfg, err = cfg.SelectProvider("two")
	if err != nil || cfg.Models["same"].Images() {
		t.Fatal("provider-qualified model collision", err)
	}
}

func TestModelPromptLayers(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	configFile(t, filepath.Join(home, "settings.json"), `{"model_provider":"one","model":"same"}`)
	configFile(t, filepath.Join(home, "models.json"), `{"providers":{
		"one":{"base_url":"http://localhost/v1","models":{"same":{"all_requests_prompt":"first\nsecond","agent_prompt":"global"}}},
		"two":{"base_url":"http://localhost/v2","models":{"same":{}}}
	}}`)
	configFile(t, filepath.Join(cwd, ".clara", "models.json"), `{"providers":{"one":{"models":{"same":{"agent_prompt":"project"}}}}}`)
	options := LoadOptions{Cwd: cwd, SkipCloud: true}
	cfg, err := LoadWith(t.Context(), options)
	if err != nil {
		t.Fatal(err)
	}
	if m := cfg.Models["same"]; m.AllRequestsPrompt != "first\nsecond" || m.AgentPrompt != "project" {
		t.Fatal("model prompts did not merge independently")
	}
	if m := cfg.Providers["two"].Models["same"]; m.AllRequestsPrompt != "" || m.AgentPrompt != "" {
		t.Fatal("model prompts escaped the selected provider")
	}
	options.Overrides = []string{`model_providers.one.models.same.all_requests_prompt=""`}
	cfg, err = LoadWith(t.Context(), options)
	if err != nil || cfg.Models["same"].AllRequestsPrompt != "" || cfg.Models["same"].AgentPrompt != "project" {
		t.Fatal("failed to clear just one model prompt", err)
	}
}

func TestPromptSuggestionsConfig(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	load := func(want bool, overrides ...string) {
		t.Helper()
		cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: overrides})
		if err != nil || Enabled(cfg.TUI.PromptSuggestions) != want {
			t.Fatalf("want suggestions %t, got %t, %v", want, Enabled(cfg.TUI.PromptSuggestions), err)
		}
	}
	path := filepath.Join(home, "settings.json")
	fixtureSettings(t, path, exampleConfig)
	load(true)
	configFile(t, path, withFields(`"tui":{"prompt_suggestions":false}`))
	load(false)
	configFile(t, filepath.Join(root, ".clara", "settings.json"), `{"tui":{"prompt_suggestions":true}}`)
	load(true)
	load(false, "tui.prompt_suggestions=false")
}

func TestPlanApprovalModeSetting(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	file := filepath.Join(home, "settings.json")
	load := func(want bool, overrides ...string) {
		t.Helper()
		cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: overrides})
		if err != nil {
			t.Fatal(err)
		}
		if Enabled(cfg.DisablePlanModeOnApproval) != want || Enabled(cfg.DefaultPlanMode) {
			t.Fatalf("expected automatic exit = %t with new sessions starting in Agent mode", want)
		}
	}
	fixtureSettings(t, file, withFields(`"default_plan_mode":false`))
	load(true)
	fixtureSettings(t, file, withFields(`"default_plan_mode":false,"disable_plan_mode_on_approval":false`))
	load(false)
	load(true, "disable_plan_mode_on_approval=true")
}

func TestMCPProtocolVersion(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	configFile(t, filepath.Join(home, "mcp.json"), `{"auv":{"command":"auv","args":["mcp","serve"],"protocol_version":"2025-03-26"},"other":{"command":"other"}}`)
	const key = "mcp_servers.auv.protocol_version"
	for _, test := range []struct {
		name, override, want string
	}{
		{name: "file", want: "2025-03-26"},
		{name: "override", override: key + `="2025-11-25"`, want: "2025-11-25"},
		{name: "reset", override: key + `=""`},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := LoadOptions{Cwd: root, Root: root}
			if test.override != "" {
				options.Overrides = []string{test.override}
			}
			cfg, err := LoadWith(t.Context(), options)
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.MCP["auv"].Server("auv", root).ProtocolVersion; got != test.want {
				t.Fatalf("auv protocol version = %q, want %q", got, test.want)
			}
			if got := cfg.MCP["other"].Server("other", root).ProtocolVersion; got != "" {
				t.Fatalf("unexpected protocol version for other server: %q", got)
			}
		})
	}
	_, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: []string{key + `="2099-01-01"`}})
	if err == nil || !strings.Contains(err.Error(), "configuration command line: "+key+": "+key+": unsupported MCP protocol version") {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestStatusLineCacheFields(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	fixtureSettings(t, filepath.Join(home, "settings.json"), exampleConfig)
	cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: []string{`tui.status_line=["session_cache_efficiency","state","round_cache_efficiency"]`}})
	if err != nil || len(cfg.TUI.StatusLine) != 3 || cfg.TUI.StatusLine[0] != "session_cache_efficiency" {
		t.Fatal("cache fields not accepted", err)
	}
	if _, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: []string{`tui.status_line=["unknown_cache_field"]`}}); err == nil {
		t.Fatal("unknown status field accepted")
	}
}
func TestQuotedKeysAndUnknownFieldsAreActionable(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	fixtureSettings(t, filepath.Join(home, "settings.json"), exampleConfig)
	cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: []string{`model_providers.one.models."a.b"={input_modalities=["text"],supported_reasoning_levels=["high"]}`, `model=a.b`, `model_reasoning_effort=high`}})
	if err != nil || cfg.DefaultModel != "a.b" || cfg.Models["a.b"].Images() {
		t.Fatal("quoted TOML paths failed", err)
	}
	for _, override := range []string{`profiles.test.model=x`, `model_providers.one.api_key="private-fixture"`, `tui.keymap.composer.submit="esc"`} {
		if strings.Contains(override, "api_key") {
			override += "\nnot_a_field=\"secret-value\""
		}
		_, err := LoadWith(context.Background(), LoadOptions{Cwd: root, Root: root, Overrides: []string{override}})
		if err == nil {
			t.Fatal("invalid configuration accepted", override)
		}
		if strings.Contains(err.Error(), "private-fixture") || strings.Contains(err.Error(), "secret-value") {
			t.Fatal("secret in diagnostic", err)
		}
	}
}
func TestNonGitScopeAndInlineSecrets(t *testing.T) {
	home, parent := t.TempDir(), t.TempDir()
	cwd := filepath.Join(parent, "child")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLARA_CODE_HOME", home)
	fixtureSettings(t, filepath.Join(home, "settings.json"), exampleConfig)
	configFile(t, filepath.Join(parent, ".clara", "settings.json"), `{"model":"wrong"}`)
	cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: cwd, Root: cwd})
	if err != nil || cfg.DefaultModel != "same" {
		t.Fatal("non-Git parent leaked", err)
	}
	if _, err := cfg.Factory(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Redact("key=secret-fixture"); got != "key=[redacted]" {
		t.Fatal(got)
	}
	if cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: parent, Root: cwd}); err != nil || cfg.DefaultModel != "wrong" {
		t.Fatal("working directory does not determine project scope")
	}
}

func TestDocumentedExampleAndEmptyReasoningCatalog(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	for _, name := range []string{"settings", "models", "auth", "tools", "keybindings", "mcp"} {
		data, err := os.ReadFile("../../../cmd/clara-code/example/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		configFile(t, filepath.Join(home, name+".json"), string(data))
	}
	cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	other, err := cfg.SelectProvider("other")
	if err != nil {
		t.Fatal(err)
	}
	if other.Models["coding"].Effort != "" || !other.Models["coding"].Allows("") || other.Models["coding"].Images() {
		t.Fatal("root reasoning leaked into incompatible provider")
	}
	if len(cfg.TUI.Bindings("picker")) == 0 {
		t.Fatal("documented keys not loaded")
	}
}

func TestInlineAPIKeyOverridesAndRedaction(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	fixtureSettings(t, filepath.Join(home, "settings.json"), exampleConfig)
	t.Setenv("CLARA_CODE_API_KEY", "environment-secret")
	cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: []string{`model_providers.one.api_key="command-secret"`}})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Connection().APIKey != "command-secret" {
		t.Fatal("command-line API key did not override environment")
	}
	if got := cfg.Redact("command-secret environment-secret secret-fixture"); strings.Contains(got, "command-secret") || strings.Contains(got, "environment-secret") {
		t.Fatal("API key appeared in diagnostics")
	}
	for _, field := range []string{"api_key_file", "env_key", "key_env", "bearer_token"} {
		_, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: []string{"model_providers.one." + field + `="private-value"`}})
		if err == nil || strings.Contains(err.Error(), "private-value") {
			t.Fatal("obsolete authentication setting accepted or leaked its value", field)
		}
	}
}

func TestImageSubmissionLimitsAreOptional(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	fixtureSettings(t, filepath.Join(home, "settings.json"), exampleConfig)
	for _, overrides := range [][]string{
		nil,
		{"images.max_attachments=0", "images.max_total_bytes=0"},
		{"images.max_attachments=-1", "images.max_total_bytes=-1"},
	} {
		cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: overrides})
		if err != nil {
			t.Fatal(err)
		}
		if limits := cfg.Images.Defaults(); limits.ExceedsAttachmentCount(17) || limits.ExceedsTotalBytes(17<<20) {
			t.Fatalf("unexpected image submission caps: %+v", limits)
		}
	}
	for _, override := range []string{"images.max_attachments=-2", "images.max_total_bytes=-2"} {
		if _, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: []string{override}}); err == nil {
			t.Fatalf("accepted %s", override)
		}
	}
}

func TestCodeToolLimitsAndLongCommands(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	fixtureSettings(t, filepath.Join(home, "settings.json"), withFields(`"tui":{"input_bytes":800000}`))
	configFile(t, filepath.Join(home, "tools.json"), `{
		"parallel": 8, "output_bytes": 700000, "task_wait_seconds": 1200, "task_concurrency": 6,
		"shell":{"timeout_seconds":1800,"buffer_bytes":2000000},
		"timeouts":{"shell":1900},"web_search":{"query_runes":2000,"results":100}
	}`)
	cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.Tools
	if cfg.TUI.InputBytes != 800000 || c.Parallel != 8 || c.OutputBytes != 700000 || c.TaskWaitSeconds != 1200 || c.TaskConcurrency != 6 ||
		c.Shell.TimeoutSeconds == nil || *c.Shell.TimeoutSeconds != 1800 || c.Shell.BufferBytes != 2000000 || c.Timeouts["shell"] != 1900 || c.WebSearch.QueryRunes != 2000 || c.WebSearch.Results != 100 {
		t.Fatal("local tool settings were not applied")
	}
	for _, override := range []string{
		"tools.exec_command.timeout_seconds=10", "tools.shell.yield_seconds=1",
		"tools.shell.buffer_bytes=-1",
	} {
		_, err := LoadWith(t.Context(), LoadOptions{Cwd: root, Root: root, Overrides: []string{override}})
		if err == nil || !strings.Contains(err.Error(), strings.SplitN(override, "=", 2)[0]) {
			t.Fatalf("expected a configuration error for %s, got %v", override, err)
		}
	}
}

func TestRemovedShellConfiguration(t *testing.T) {
	for _, tc := range []struct{ key, body string }{
		{"tools.bash.timeout_seconds", `{"tools":{"bash":{"timeout_seconds":10}}}`},
	} {
		t.Run(tc.key, func(t *testing.T) {
			home, root := t.TempDir(), t.TempDir()
			t.Setenv("CLARA_CODE_HOME", home)
			expectError := func(source string, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), source) || !strings.Contains(err.Error(), "tools.shell") {
					t.Fatalf("expected migration error for %s, got %v", source, err)
				}
			}
			options := LoadOptions{Cwd: root, Root: root, Overrides: []string{tc.key + "=10"}}
			_, err := LoadWith(t.Context(), options)
			expectError("-c", err)
			options.Overrides = []string{"tools.shell.timeout_seconds=20", "tools.timeouts.shell=30"}
			project := filepath.Join(root, ".clara", "settings.json")
			configFile(t, project, tc.body)
			_, err = LoadWith(t.Context(), options)
			expectError(project, err)
			user := filepath.Join(home, "settings.json")
			configFile(t, user, tc.body)
			_, err = LoadWith(t.Context(), options)
			expectError(user, err)
			_, err = userConfig(t.Context(), home, nil)
			expectError(user, err)
		})
	}
}

func TestHomeIsSingleConfigRoot(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLARA_CODE_HOME", "")
	for _, key := range []string{"HOME", "USERPROFILE", "home"} {
		t.Setenv(key, dir)
	}
	home, err := Home()
	if err != nil || home != filepath.Join(dir, ".clara") {
		t.Fatalf("Home() = %q, %v", home, err)
	}
	configFile(t, filepath.Join(home, "settings.json"), `{"theme":"ocean"}`)
	configFile(t, filepath.Join(home, "agent", "settings.json"), "invalid")
	configFile(t, filepath.Join(home, "prompts", "check.md"), "check")
	cfg, err := LoadWith(t.Context(), LoadOptions{Cwd: dir, SkipCloud: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sources) != 1 || cfg.Sources[0] != filepath.Join(home, "settings.json") || cfg.Theme != "ocean" ||
		cfg.Resources["prompts"]["check"] != filepath.Join(home, "prompts", "check.md") {
		t.Fatalf("unexpected roots or resources %v %v", cfg.Sources, cfg.Resources)
	}
	if _, err := os.Stat(filepath.Join(home, "cloud")); !os.IsNotExist(err) {
		t.Errorf("local startup touched Cloud data: %v", err)
	}
	override := t.TempDir()
	t.Setenv("CLARA_CODE_HOME", override)
	if got, err := Home(); err != nil || got != override {
		t.Fatalf("overridden Home() = %q, %v", got, err)
	}
}

func TestTimeoutPrecedenceAndRange(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	configFile(t, filepath.Join(home, "settings.json"), `{
		"model_provider":"gateway", "model":"custom",
		"timeouts":{"session_write_seconds":35,"login_seconds":360,"cloud_request_seconds":45,"device_connect_seconds":12,"clipboard_seconds":8},
		"acp_agents":{"slow":{"command":"test","connect_timeout_sec":90000}}
	}`)
	configFile(t, filepath.Join(home, "models.json"), `{"providers":{"gateway":{
		"base_url":"http://localhost:4321","request_timeout_ms":90000000,"stream_idle_timeout_ms":66000,
		"models":{"custom":{"id":"provider-id","request_timeout_ms":100000000,"stream_idle_timeout_ms":0},"inherited":{}}
	}}}`)
	configFile(t, filepath.Join(home, "tools.json"), `{
		"default_timeout_seconds":90000, "task_wait_seconds":90001, "timeouts":{"shell":90002},
		"shell":{"timeout_seconds":90001},"channels":{"asr":{"request_timeout_seconds":90003}}
	}`)
	configFile(t, filepath.Join(home, "mcp.json"), `{"slow":{"command":"test","connect_timeout_sec":90000,"tool_timeout_sec":90002}}`)
	opts := LoadOptions{Cwd: root, SkipCloud: true, Overrides: []string{"timeouts.http_seconds=75"}}
	cfg, err := LoadWith(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Connection().requestClient(cfg.DefaultModel); got.timeout != 100000*time.Second || got.idle != 0 {
		t.Fatalf("model override: %+v", got)
	}
	if got := cfg.Connection().requestClient("inherited"); got.timeout != 25*time.Hour || got.idle != 66*time.Second {
		t.Fatalf("provider fallback: %+v", got)
	}
	if cfg.Tools.Channels["asr"].RequestTimeoutSeconds != 90003 || cfg.ACP["slow"].ConnectTimeoutSec != 90000 || cfg.MCP["slow"].Server("slow", root).Timeout != 0 {
		t.Fatal("channel, ACP or MCP setting lost")
	}
	user, err := UserTimeouts(home, opts.Overrides)
	if err != nil || user != cfg.Timeouts || user.Clipboard() != 8*time.Second {
		t.Fatalf("account command timeout mismatch: %+v %v", user, err)
	}
	ctx := user.Context(t.Context())
	if deviceagent.RequestTimeout(ctx) != 75*time.Second || core.ToolLimitsFrom(ctx).PersistTimeout != 35*time.Second {
		t.Fatal("context did not carry user settings")
	}
	for _, key := range []string{
		"timeouts.session_write_seconds=2147484", "timeouts.http_seconds=-1",
		"tools.web_search.request_timeout_seconds=-1", "tools.channels.asr.request_timeout_seconds=9223372037",
		"acp_agents.slow.connect_timeout_sec=-1", "mcp_servers.slow.tool_timeout_sec=9223372037",
		"model_providers.gateway.models.custom.request_timeout_ms=9223372036855", "model_providers.gateway.stream_idle_timeout_ms=-1",
	} {
		opts.Overrides = []string{key}
		if _, err := LoadWith(t.Context(), opts); err == nil {
			t.Errorf("accepted %s", key)
		}
	}
	configFile(t, filepath.Join(home, "settings.json"), "invalid = [")
	user, err = UserTimeouts(home, nil)
	if err != nil || user != (Timeouts{}) {
		t.Fatalf("broken settings blocked account commands: %+v %v", user, err)
	}
	user, err = UserTimeouts(home, []string{"timeouts.cloud_request_seconds=0", "timeouts.session_write_seconds=2147483"})
	if err != nil || user.SessionWriteSeconds != 2147483 || deviceagent.RequestTimeout(user.Context(t.Context())) != time.Minute {
		t.Fatalf("user reset: %+v %v", user, err)
	}
}
