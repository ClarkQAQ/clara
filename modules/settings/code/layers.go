package setting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"clara/pkg/util/jsonmerge"
)

func readObject(path string) (map[string]any, []byte, error) {
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return make(map[string]any), nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var object map[string]any
	if decoder.Decode(&object) != nil || object == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, nil, fmt.Errorf("configuration %s: expected a JSON object", path)
	}
	return object, body, nil
}

var configFiles = [...]string{"settings.json", "models.json", "tools.json", "mcp.json", "keybindings.json", "auth.json"}

type configDocuments map[string]map[string]any

func readDocuments(ctx context.Context, dir string, user bool) (configDocuments, error) {
	docs := make(configDocuments)
	for _, name := range configFiles {
		if !user && name == "auth.json" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		object, body, err := readObject(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if body != nil {
			docs[name] = object
		}
	}
	return docs, nil
}

func documentFields(path string, object map[string]any) (map[string]any, error) {
	name := filepath.Base(path)
	var fields map[string]any
	switch name {
	case "models.json":
		if len(object) == 0 {
			return nil, nil
		}
		fields = map[string]any{"model_providers": object["providers"]}
		if _, ok := object["providers"]; !ok || len(object) != 1 {
			return nil, fmt.Errorf("configuration %s: expected providers", path)
		}
	case "tools.json":
		fields = map[string]any{"tools": object}
	case "mcp.json":
		fields = map[string]any{"mcp_servers": object}
	case "keybindings.json":
		fields = map[string]any{"tui": map[string]any{"keymap": object}}
	case "auth.json":
		fields = make(map[string]any)
		if providers, ok := object["providers"]; ok {
			fields["model_providers"] = providers
		}
		if channels, ok := object["channels"]; ok {
			fields["tools"] = map[string]any{"channels": channels}
		}
	default:
		fields = object
	}
	return fields, nil
}

func (docs configDocuments) load(dir string, apply func(map[string]any, string)) error {
	for _, name := range configFiles {
		object, ok := docs[name]
		if !ok {
			continue
		}
		path := filepath.Join(dir, name)
		fields, err := documentFields(path, object)
		if err != nil {
			return err
		}
		if err := checkShellKeys(fields); err != nil {
			return fmt.Errorf("configuration %s: %w", path, err)
		}
		if _, exists := fields["context_bytes"]; exists {
			return fmt.Errorf("configuration %s: context_bytes was removed; use compaction and model context_window", path)
		}
		if len(fields) != 0 {
			apply(fields, path)
		}
	}
	return nil
}

func decodeConfig(fields map[string]any, origins map[string]string) (Config, error) {
	data, err := json.Marshal(fields)
	if err != nil {
		return Config{}, errors.New("configuration merge failed")
	}
	var c Config
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		if invalid, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
			return Config{}, fmt.Errorf("configuration %s: invalid value at %s", originFor(origins, invalid.Field), invalid.Field)
		}
		if value, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			key := strings.Trim(value, "\"")
			for path := range origins {
				if strings.HasSuffix(path, "."+key) {
					key = path
					break
				}
			}
			return Config{}, fmt.Errorf("configuration %s: unknown key %s", originFor(origins, key), key)
		}
		return Config{}, errors.New("configuration contains an invalid field or type")
	}
	return c, nil
}

type configLayers struct {
	fields, settings    map[string]any
	origins             map[string]string
	sources             []string
	userPath, userCloud string
}

func (l *configLayers) apply(fields map[string]any, path string) {
	jsonmerge.Overlay(l.fields, fields)
	recordOrigins(fields, "", path, l.origins)
	l.sources = append(l.sources, path)
}

// A pending edit replaces one document in the last scope before any layers are merged.
func readLayers(ctx context.Context, dirs []string, name string, replacement map[string]any) (*configLayers, error) {
	var edits configDocuments
	if replacement != nil {
		edits = configDocuments{name: replacement}
	}
	return stagedLayers(ctx, dirs, edits)
}

func stagedLayers(ctx context.Context, dirs []string, edits configDocuments) (*configLayers, error) {
	l := &configLayers{fields: make(map[string]any), origins: make(map[string]string)}
	for i, dir := range dirs {
		docs, err := readDocuments(ctx, dir, i == 0)
		if err != nil {
			return nil, err
		}
		if i == len(dirs)-1 {
			for file, doc := range edits {
				docs[file] = doc
			}
		}
		if err := docs.load(dir, l.apply); err != nil {
			return nil, err
		}
		if i == 0 {
			l.userPath = filepath.Join(dir, "settings.json")
			l.settings = docs["settings.json"]
			id, _ := l.settings["model_provider"].(string)
			providers, _ := l.fields["model_providers"].(map[string]any)
			if cloudID(id) && providers[id] == nil {
				l.userCloud = id
			}
		}
	}
	return l, nil
}

func (l *configLayers) savedCloud() bool {
	return l.userCloud != "" && l.origins["model_provider"] == l.userPath
}

func (l *configLayers) decode() (Config, error) {
	c, err := decodeConfig(l.fields, l.origins)
	if err != nil {
		return Config{}, err
	}
	c.Origins, c.Sources = l.origins, l.sources
	if c.ModelProvider == "" && len(c.Providers) == 1 {
		for id := range c.Providers {
			c.ModelProvider = id
		}
	}
	// A project provider with the same name cannot shadow an explicitly saved Cloud default.
	if l.savedCloud() {
		c.ModelProvider = c.availableCloudID(l.userCloud)
	}
	return c, nil
}

func savedConfig(ctx context.Context, dirs []string, name string, replacement map[string]any) (Config, error) {
	layers, err := readLayers(ctx, dirs, name, replacement)
	if err != nil {
		return Config{}, err
	}
	return layers.decode()
}
