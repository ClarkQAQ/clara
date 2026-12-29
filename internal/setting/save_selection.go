package setting

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"clara/internal/filelock"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

func decodeUserConfig(body []byte) (Config, error) {
	var layer map[string]any
	if err := toml.Unmarshal(body, &layer); err != nil {
		return Config{}, err
	}
	if err := checkShellKeys(layer); err != nil {
		return Config{}, err
	}
	discardObsoleteSettings(layer)
	data, err := toml.Marshal(layer)
	if err != nil {
		return Config{}, err
	}
	var user Config
	err = toml.NewDecoder(bytes.NewReader(data)).DisallowUnknownFields().Decode(&user)
	return user, err
}

func readUserConfig(home string) ([]byte, Config, error) {
	body, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, Config{}, err
	}
	user, err := decodeUserConfig(body)
	if errors.Is(err, errLegacyShellConfig) {
		return nil, Config{}, fmt.Errorf("invalid user config.toml: %w", err)
	}
	if err != nil {
		return nil, Config{}, errors.New("invalid user config.toml")
	}
	return body, user, nil
}

// CanSaveSelection checks the user file independently of project and launch overrides.
func (c Config) CanSaveSelection(sel appwire.Selection) error {
	_, user, err := readUserConfig(c.Home)
	if err != nil {
		return err
	}
	return c.checkSelection(user, sel)
}

func (c Config) checkSelection(user Config, sel appwire.Selection) error {
	provider, ok := c.Providers[sel.Provider]
	if !ok || sel.Provider == "" {
		return errors.New("no user provider")
	}
	profile, ok := provider.Models[sel.Model]
	if !ok || !core.ValidRuntime(sel.RuntimeMode) || !profile.Allows(model.ReasoningEffort(sel.Effort)) || !profile.Allows(model.ReasoningEffort(sel.PlanEffort)) {
		return errors.New("model or reasoning setting is unavailable")
	}

	local, exists := user.Providers[sel.Provider]
	if sel.Provider == c.CloudProvider {
		if exists {
			return errors.New("a local provider now uses the Cloud provider ID")
		}
		return nil
	}
	if !exists || local.BaseURL == "" || strings.TrimSuffix(local.BaseURL, "/") != strings.TrimSuffix(provider.BaseURL, "/") {
		return errors.New("provider needs project or launch settings")
	}
	saved, declared := local.Models[sel.Model]
	userDefault := sel.Model == user.DefaultModel && (sel.Provider == user.ModelProvider || user.ModelProvider == "" && len(user.Providers) == 1)
	if !declared && !userDefault {
		return errors.New("model needs project or launch settings")
	}
	if cmp.Or(saved.ID, sel.Model) != cmp.Or(profile.ID, sel.Model) {
		return errors.New("user configuration maps this model to another ID")
	}
	if !saved.Allows(model.ReasoningEffort(sel.Effort)) || !saved.Allows(model.ReasoningEffort(sel.PlanEffort)) {
		return errors.New("reasoning level needs project or launch settings")
	}
	return nil
}

func (c Config) SaveSelection(ctx context.Context, sel appwire.Selection) error {
	return editUserConfig(ctx, c.Home, func(user Config, body []byte) ([]byte, error) {
		if err := c.checkSelection(user, sel); err != nil {
			return nil, err
		}
		return updateRootStrings(body, map[string]string{
			"model_provider": sel.Provider, "model": sel.Model, "model_reasoning_effort": sel.Effort,
			"plan_mode_reasoning_effort": sel.PlanEffort, "runtime_mode": sel.RuntimeMode,
		})
	})
}

func editUserConfig(ctx context.Context, home string, edit func(Config, []byte) ([]byte, error)) error {
	if err := os.MkdirAll(home, 0700); err != nil {
		return err
	}
	lock, err := filelock.Acquire(ctx, filepath.Join(home, "config.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	body, user, err := readUserConfig(home)
	if err != nil {
		return err
	}
	next, err := edit(user, body)
	if err != nil || bytes.Equal(body, next) {
		return err
	}
	if len(next) > maxConfigBytes {
		return errors.New("user config.toml would exceed 1 MiB")
	}
	check, err := decodeUserConfig(next)
	if err != nil {
		return errors.New("could not update user config.toml")
	}
	if err := check.validate(); err != nil {
		return err
	}
	file, err := os.CreateTemp(home, ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(next)
	if err := errors.Join(err, file.Sync(), file.Close(), ctx.Err()); err != nil {
		return err
	}
	path := filepath.Join(home, "config.toml")
	if body == nil {
		// A config created by another process must survive the first write.
		if err := os.Link(file.Name(), path); errors.Is(err, os.ErrExist) {
			return configAlreadyExists(path)
		} else {
			return err
		}
	}
	return os.Rename(file.Name(), path)
}

func lineEnding(body []byte) []byte {
	if bytes.Contains(body, []byte("\r\n")) {
		return []byte("\r\n")
	}
	return []byte("\n")
}

// Replace only root value spans. Re-encoding a decoded TOML document loses its comments.
func updateRootStrings(body []byte, values map[string]string) ([]byte, error) {
	var parser unstable.Parser
	parser.Reset(body)
	var out bytes.Buffer
	start, end := 0, len(body)
	for parser.NextExpression() {
		expr := parser.Expression()
		if expr.Kind != unstable.KeyValue {
			end = bytes.LastIndexByte(body[:expr.Child().Raw.Offset], '\n') + 1
			break
		}
		key := expr.Key()
		if !key.Next() || !key.IsLast() {
			continue
		}
		name := string(key.Node().Data)
		value, ok := values[name]
		if !ok {
			continue
		}
		delete(values, name)
		node := expr.Value()
		if node.Kind != unstable.String {
			return nil, fmt.Errorf("expected a string for %s", name)
		}
		if value == string(node.Data) {
			continue
		}
		data, err := toml.Marshal(map[string]string{name: value})
		if err != nil {
			return nil, err
		}
		_, encoded, _ := bytes.Cut(data, []byte(" = "))
		out.Write(body[start:node.Raw.Offset])
		out.Write(bytes.TrimSpace(encoded))
		start = int(node.Raw.Offset + node.Raw.Length)
	}
	if err := parser.Error(); err != nil {
		return nil, errors.New("invalid user config.toml")
	}
	out.Write(body[start:end])
	if len(values) > 0 {
		fields, err := toml.Marshal(values)
		if err != nil {
			return nil, err
		}
		eol := lineEnding(body)
		if end > 0 && body[end-1] != '\n' {
			out.Write(eol)
		}
		out.Write(bytes.ReplaceAll(fields, []byte("\n"), eol))
	}
	out.Write(body[end:])
	return out.Bytes(), nil
}

// StageSelection resolves a direct /model change without publishing it before confirmation.
func (c Config) StageSelection(meta appwire.Selection, provider, name, effort string, planMode bool) (appwire.Selection, error) {
	if provider != "" && len(c.Providers) > 0 {
		var err error
		c, err = c.SelectProvider(provider)
		if err != nil {
			return meta, err
		}
	}
	profile, ok := c.Models[name]
	if !ok {
		return meta, errors.New("model is not configured")
	}
	special := core.UsesHighestEffort(effort)
	if !special && !profile.Allows(model.ReasoningEffort(effort)) {
		return meta, errors.New("reasoning effort is not supported by this model")
	}
	cloud := c.UsingCloud()
	if planMode && !special || meta.Model != name || meta.Provider != c.ModelProvider || meta.Cloud != cloud {
		meta.PlanModelDefault = false
	}
	meta.Provider, meta.Model, meta.Cloud = c.ModelProvider, name, cloud
	if !profile.Allows(model.ReasoningEffort(meta.Effort)) {
		meta.Effort = string(profile.Effort)
	}
	if !profile.Allows(model.ReasoningEffort(meta.PlanEffort)) {
		meta.PlanEffort = string(c.PlanEffort)
		if !profile.Allows(c.PlanEffort) {
			meta.PlanEffort = string(profile.Effort)
		}
	}
	if special {
		meta.RuntimeMode = effort
		return meta, nil
	}
	meta.RuntimeMode = ""
	if planMode {
		meta.PlanEffort = effort
	} else {
		meta.Effort = effort
	}
	return meta, nil
}
