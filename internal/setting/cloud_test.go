package setting

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clara/internal/deviceagent"
	"clara/pkg/appwire"
	"clara/pkg/model"
)

func TestCloudCredentialLifecycle(t *testing.T) {
	for _, scenario := range []string{"upstream401", "expired", "switched", "switchedThenRejected"} {
		t.Run(scenario, func(t *testing.T) {
			home := t.TempDir()
			login := deviceagent.Session{Account: "account", Device: "device", Token: "initial-token"}
			save := func(state deviceagent.Session) {
				data, _ := json.Marshal(state)
				configFile(t, filepath.Join(home, "cloud", "state.json"), string(data))
			}
			received, proceed := make(chan struct{}), make(chan struct{})
			cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer initial-token" {
					t.Error("incorrect login")
				}
				if r.URL.Path == "/api/desktop/models" {
					fmt.Fprint(w, `{"default_alias":"coding","models":[{"alias":"coding","modalities":["text"]}]}`)
					return
				}
				close(received)
				<-proceed
				switch scenario {
				case "switched":
					fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"stale"}]}]}`)
					return
				case "expired", "switchedThenRejected":
					w.Header().Set("Clara-Error-Code", "login_required")
				}
				http.Error(w, `{"error":{"message":"Unauthorized"}}`, http.StatusUnauthorized)
			}))
			defer cloud.Close()
			login.Instance = cloud.URL
			save(login)
			cfg, err := (Config{Home: home}).RefreshCloud(t.Context())
			if err != nil || !cfg.CloudLoggedIn() || cfg.Connection().APIKey != "" || strings.Contains(cfg.Redact(login.Token), login.Token) {
				t.Fatal("unexpected provider credentials", err)
			}
			factory, err := cfg.Factory()
			if err != nil {
				t.Fatal(err)
			}
			lm, err := factory(t.Context(), "coding")
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				_, err := lm.Generate(t.Context(), model.Call{Prompt: []model.Message{model.NewUserMessage("test")}})
				result <- err
			}()
			<-received
			expected := login.Token
			if strings.HasPrefix(scenario, "switched") {
				expected = "replacement-token"
				save(deviceagent.Session{Device: login.Device, Account: "other", Token: expected, Instance: "https://other.invalid"})
			} else if scenario == "expired" {
				expected = ""
			}
			close(proceed)
			if err := <-result; err == nil {
				t.Fatal("accepted a stale response")
			}
			state, err := deviceagent.ReadSession(home)
			if err != nil || state.Token != expected {
				t.Fatal("wrong session retained", err)
			}
		})
	}
}

func TestCloudLocalSessionDefaults(t *testing.T) {
	ctx := t.Context()
	home, project := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	t.Setenv("CLARA_CODE_API_KEY", "local-environment")
	t.Setenv("CLARA_CODE_MODEL_PROVIDER", "")
	t.Setenv("CLARA_CODE_ENDPOINT", "")
	configFile(t, filepath.Join(home, "config.toml"), "model_provider='clara-cloud'\nmodel='missing'\n[model_providers.local]\nbase_url='https://local.invalid/v1'\n")
	config, err := LoadWith(ctx, LoadOptions{Root: project, Cwd: project})
	if err != nil || !errors.Is(config.CloudError, ErrCloudLogin) || len(config.Models) != 0 || config.Connection().APIKey != "" {
		t.Fatalf("Cloud profile synthesized offline: %v", err)
	}
	local, err := config.ForSession(ctx, appwire.Selection{Provider: "local", Model: "previous"}, false)
	if err != nil || local.Models["previous"].ID != "previous" || len(config.Providers["local"].Models) != 0 {
		t.Fatalf("implicit local alias on resume: %v", err)
	}
}

func TestCloudDefaultWithProjectProviderCollision(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	for _, key := range []string{"MODEL", "MODEL_PROVIDER", "ENDPOINT", "PROTOCOL", "API_KEY"} {
		t.Setenv("CLARA_CODE_"+key, "")
	}
	configFile(t, filepath.Join(home, "config.toml"), "model_provider='clara-cloud'\nmodel='coding'\n")
	project := filepath.Join(dir, ".agents", "clara-code.toml")
	const local = "[model_providers.clara-cloud]\nbase_url='http://localhost:9000/v1'\n"
	configFile(t, project, local)
	t.Setenv("CLARA_CODE_API_KEY", "local-key")
	load := func() Config {
		t.Helper()
		cfg, err := LoadWith(t.Context(), LoadOptions{Root: dir, Cwd: dir})
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	cfg := load()
	if !cfg.UsingCloud() || cfg.ModelProvider != "@clara-cloud" || !errors.Is(cfg.CloudError, ErrCloudLogin) || len(cfg.Providers["clara-cloud"].Models) != 0 {
		t.Fatalf("local project captured Cloud default: %q", cfg.ModelProvider)
	}
	configFile(t, project, "model_provider='clara-cloud'\n"+local)
	cfg = load()
	if cfg.UsingCloud() || cfg.Connection().BaseURL != "http://localhost:9000/v1" {
		t.Fatal("explicit project model_provider ignored")
	}
	restored, err := cfg.ForSession(t.Context(), appwire.Selection{Cloud: true, Provider: "clara-cloud", Model: "coding"}, false)
	if err != nil || !restored.UsingCloud() || restored.ModelProvider != "@clara-cloud" || restored.Connection().BaseURL != "" {
		t.Fatal("project captured a saved Cloud session", err)
	}
	if err := os.Remove(project); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLARA_CODE_MODEL_PROVIDER", "clara-cloud")
	t.Setenv("CLARA_CODE_MODEL", "coding")
	t.Setenv("CLARA_CODE_ENDPOINT", "http://localhost:8080/v1")
	cfg = load()
	if cfg.UsingCloud() || cfg.ModelProvider != "clara-cloud" || cfg.Connection().BaseURL != "http://localhost:8080/v1" {
		t.Fatal("existing environment provider was replaced by Cloud")
	}
}
