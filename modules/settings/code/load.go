package setting

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"clara/pkg/core"
	"github.com/pelletier/go-toml/v2"
)

var errLegacyShellConfig = errors.New("tools.bash was removed. Use tools.shell")

func checkShellKeys(layer map[string]any) error {
	tools, _ := layer["tools"].(map[string]any)

	if tools["bash"] != nil {
		return errLegacyShellConfig
	}
	return nil
}

type LoadOptions struct {
	Cwd, Root, Model      string
	Overrides             []string
	Reload                bool
	SkipCloud, DeferCloud bool
}

func LoadWith(ctx context.Context, o LoadOptions) (Config, error) {
	home, err := Home()
	if err != nil {
		return Config{}, err
	}
	return loadWith(ctx, o, home)
}

func loadWith(ctx context.Context, o LoadOptions, home string) (Config, error) {
	cwd, err := canonical(o.Cwd)
	if err != nil {
		return Config{}, err
	}
	o.Cwd, o.Root = cwd, cwd
	roots := ConfigDirs(home, cwd)
	layers, err := readLayers(ctx, roots, "", nil)
	if err != nil {
		return Config{}, err
	}
	env := map[string]any{}
	for key, name := range map[string]string{"CLARA_CODE_MODEL": "model", "CLARA_CODE_MODEL_PROVIDER": "model_provider", "CLARA_CODE_EFFORT": "model_reasoning_effort", "CLARA_CODE_MODEL_REASONING_EFFORT": "model_reasoning_effort", "CLARA_CODE_PLAN_MODE_REASONING_EFFORT": "plan_mode_reasoning_effort"} {
		if value := os.Getenv(key); value != "" {
			env[name] = value
		}
	}
	if os.Getenv("CLARA_CODE_CONTEXT_BYTES") != "" {
		return Config{}, errors.New("CLARA_CODE_CONTEXT_BYTES was removed; use compaction and model context_window")
	}
	compaction := map[string]any{}
	for _, field := range []string{"reserve_tokens", "background_tokens", "keep_recent_tokens"} {
		key := "CLARA_CODE_COMPACTION_" + strings.ToUpper(field)
		if v := os.Getenv(key); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 0 {
				return Config{}, fmt.Errorf("%s must be a nonnegative integer", key)
			}
			compaction[field] = n
		}
	}
	if len(compaction) > 0 {
		env["compaction"] = compaction
	}
	selected, _ := layers.fields["model_provider"].(string)
	if v, ok := env["model_provider"].(string); ok {
		selected = v
	}
	if selected == "" {
		if ps, ok := layers.fields["model_providers"].(map[string]any); ok && len(ps) == 1 {
			for id := range ps {
				selected = id
			}
		}
	}
	connection := map[string]any{}
	for key, field := range map[string]string{"CLARA_CODE_ENDPOINT": "base_url", "CLARA_CODE_PROTOCOL": "wire_api", "CLARA_CODE_API_KEY": "api_key"} {
		if v := os.Getenv(key); v != "" {
			connection[field] = v
		}
	}
	providers, _ := layers.fields["model_providers"].(map[string]any)
	explicitLocal := env["model_provider"] != nil && connection["base_url"] != nil
	savedCloud := layers.savedCloud() && env["model_provider"] == nil
	if len(connection) > 0 && !savedCloud && (!cloudID(selected) || providers[selected] != nil || explicitLocal) {
		selected = cmp.Or(selected, "environment")
		env["model_provider"] = selected
		env["model_providers"] = map[string]any{selected: connection}
	}
	if value := os.Getenv("CLARA_CODE_MODEL_REASONING_EFFORT"); value != "" {
		env["model_reasoning_effort"] = value
	}
	if len(env) > 0 {
		layers.apply(env, "environment")
	}
	if err := layers.applyOverrides(o.Overrides); err != nil {
		return Config{}, err
	}
	if o.Model != "" {
		layers.apply(map[string]any{"model": o.Model}, "--model")
	}
	c, err := layers.decode()
	if err != nil {
		return Config{}, err
	}
	c.userSettings = &settingsSnapshot{base: layers.settings}
	c.Resources, err = resourcePaths(ctx, roots...)
	if err != nil {
		return Config{}, err
	}
	c.Home = home
	c.RuntimeMode = core.NormalizeRuntime(c.RuntimeMode)
	c.Options = o
	c.Options.Reload = true
	if c.Providers == nil {
		c.Providers = map[string]Provider{}
	}
	if c.virtualProvider(c.ModelProvider) {
		c.CloudProvider = c.ModelProvider
	} else if c.ModelProvider != "" {
		if _, ok := c.Providers[c.ModelProvider]; !ok {
			return Config{}, c.invalid("model_provider", "provider is not configured")
		}
		c.includeImplicitModel()
	}
	if err := c.validate(); err != nil {
		return Config{}, err
	}
	if !o.SkipCloud {
		c, err = c.loadCloud(ctx, !o.DeferCloud && (c.ModelProvider == "" || c.CloudProvider != ""))
		if err != nil {
			return Config{}, err
		}
	} else if c.CloudProvider != "" {
		c.CloudProvider, c.ModelProvider = "", ""
	}
	if c.ModelProvider != "" {
		c, err = c.SelectProvider(c.ModelProvider)
		if err != nil {
			return Config{}, err
		}
	}
	if c.Models == nil {
		c.Models = map[string]Model{}
	}
	return c, nil
}

func (c *Config) includeImplicitModel() {
	p, ok := c.Providers[c.ModelProvider]
	if !ok || c.DefaultModel == "" {
		return
	}
	if p.Models == nil {
		p.implicitModels = true
		p.Models = map[string]Model{}
	}
	if _, exists := p.Models[c.DefaultModel]; !exists {
		p.Models[c.DefaultModel] = Model{}
		p.implicitAlias = c.DefaultModel
	}
	c.Providers[c.ModelProvider] = p
}

func canonical(path string) (string, error) {
	path = cmp.Or(path, ".")
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}
func recordOrigins(m map[string]any, prefix, source string, out map[string]string) {
	for k, v := range m {
		key := prefix + k
		out[key] = source
		if child, ok := v.(map[string]any); ok {
			recordOrigins(child, key+".", source, out)
		}
	}
}
func originFor(origins map[string]string, key string) string {
	for key != "" {
		if source := origins[key]; source != "" {
			return source
		}
		i := strings.LastIndexByte(key, '.')
		if i < 0 {
			break
		}
		key = key[:i]
	}
	return "defaults"
}

func (layers *configLayers) applyOverrides(overrides []string) error {
	for _, raw := range overrides {
		key, value, ok := strings.Cut(raw, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || len(raw) > 1<<20 {
			return errors.New("-c requires a nonempty key=value")
		}
		var layer map[string]any
		if err := toml.Unmarshal([]byte(key+"="+value), &layer); err != nil {
			if err := toml.Unmarshal([]byte(key+"="+strconv.Quote(strings.Trim(strings.TrimSpace(value), "\"'"))), &layer); err != nil {
				return errors.New("-c: invalid TOML key path")
			}
		}
		if err := checkShellKeys(layer); err != nil {
			return fmt.Errorf("-c %s: %w", key, err)
		}
		layers.apply(layer, "command line: "+key)
	}
	return nil
}
