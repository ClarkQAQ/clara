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

	"clara/internal/selected/devices/code"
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
				configFile(t, filepath.Join(home, "cloud.json"), string(data))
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

func TestCloudRequestSizeAndContextOverflow(t *testing.T) {
	for _, tc := range []struct {
		code     string
		status   int
		overflow bool
	}{
		{"request_too_large", http.StatusRequestEntityTooLarge, false},
		{"context_length_exceeded", http.StatusBadRequest, true},
	} {
		t.Run(tc.code, func(t *testing.T) {
			cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Clara-Error-Code", tc.code)
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"error":{"code":%q,"message":"the model request exceeds 67108864 bytes"}}`, tc.code)
			}))
			defer cloud.Close()
			login := deviceagent.Session{Instance: cloud.URL, Account: "account", Device: "device", Token: "initial-token"}
			cfg := Config{Home: t.TempDir(), Endpoint: cloud.URL, DefaultModel: "coding", ModelProvider: CloudProviderID, CloudProvider: CloudProviderID, cloudSession: login}
			data, _ := json.Marshal(login)
			configFile(t, filepath.Join(cfg.Home, "cloud.json"), string(data))
			factory, err := cfg.Factory()
			if err != nil {
				t.Fatal(err)
			}
			lm, err := factory(t.Context(), "coding")
			if err != nil {
				t.Fatal(err)
			}
			_, err = lm.Generate(t.Context(), model.Call{Prompt: []model.Message{model.NewUserMessage("test")}})
			var provider *model.ProviderError
			overflow := errors.As(err, &provider) && provider.IsContextTooLarge()
			if err == nil || overflow != tc.overflow || !tc.overflow && !strings.Contains(err.Error(), "67108864 bytes") {
				t.Fatalf("overflow = %t: %v", overflow, err)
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
	configFile(t, filepath.Join(home, "settings.json"), `{"model_provider":"clara-cloud","model":"missing"}`)
	configFile(t, filepath.Join(home, "models.json"), `{"providers":{"local":{"base_url":"https://local.invalid/v1"}}}`)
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
	configFile(t, filepath.Join(home, "settings.json"), `{"model_provider":"clara-cloud","model":"coding"}`)
	project := filepath.Join(dir, ".clara", "settings.json")
	configFile(t, filepath.Join(dir, ".clara", "models.json"), `{"providers":{"clara-cloud":{"base_url":"http://localhost:9000/v1"}}}`)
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
	configFile(t, project, `{"model_provider":"clara-cloud"}`)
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

func TestCloudStateAndCatalogsAreSeparateFromLocalKeys(t *testing.T) {
	ctx := t.Context()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CLARA_CODE_HOME", home)
	auth := `{"providers":{},"cloud":{"device_id":"unused"}}`
	configFile(t, filepath.Join(home, "auth.json"), auth)
	configFile(t, filepath.Join(cwd, ".clara", "cloud.json"), "invalid")
	configFile(t, filepath.Join(cwd, ".clara", "auth.json"), "invalid")
	cfg, err := LoadWith(ctx, LoadOptions{Cwd: cwd, DeferCloud: true})
	if err != nil || cfg.CloudLoggedIn() || cfg.CloudError != nil {
		t.Fatal("unexpected credentials", err, cfg.CloudError)
	}
	login := deviceagent.Session{Device: "test", Instance: "https://cloud.invalid", Account: "user", Token: "fixture"}
	data, _ := json.Marshal(login)
	configFile(t, filepath.Join(home, "cloud.json"), string(data))
	cfg, err = cfg.RefreshCloudLogin(ctx)
	if err != nil || !cfg.CloudLoggedIn() {
		t.Fatal("missing root login", err, cfg.CloudError)
	}
	if err := saveModels(ctx, home, login, appwire.CloudCatalog{DefaultAlias: "model"}); err != nil {
		t.Fatal(err)
	}
	if err := saveCatalog(ctx, home, login, "tools-store.json", appwire.CloudTools{Image: true}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"models-store.json", "tools-store.json"} {
		if _, err := os.Stat(filepath.Join(home, "cloud", name)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(home, name)); !os.IsNotExist(err) {
			t.Errorf("unexpected local catalog %q", name)
		}
	}
	if cachedModels(home, login).DefaultAlias != "model" || !cachedCatalog[appwire.CloudTools](home, login, "tools-store.json").Image {
		t.Fatal("missing cached catalogs")
	}
	switched := login
	switched.Account = "other"
	if cachedModels(home, switched).DefaultAlias != "" || cachedCatalog[appwire.CloudTools](home, switched, "tools-store.json").Image {
		t.Fatal("catalog crossed account boundary")
	}
	if err := deviceagent.Invalidate(ctx, home, login.Token); err != nil {
		t.Fatal(err)
	}
	if got, err := deviceagent.ReadSession(home); err != nil || got.Device != login.Device || got.Token != "" || got.Account != "" {
		t.Fatal("unexpected session after invalidation", err)
	}
	if body, err := os.ReadFile(filepath.Join(home, "auth.json")); err != nil || string(body) != auth {
		t.Error("Cloud changed local credentials", err)
	}
}
