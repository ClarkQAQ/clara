package setting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"clara/pkg/util/jsonmerge"
	"github.com/pelletier/go-toml/v2"
)

// Editor works on one saved scope. Project writes validate against the inherited global files.
type Editor struct {
	Project, HasProject bool
	dirs                []string
	base                configDocuments
	view                map[string]any
}

func OpenEditor(ctx context.Context, home, cwd string, project bool) (*Editor, error) {
	dirs := ConfigDirs(home, cwd)
	hasProject := len(dirs) > 1
	if project && !hasProject {
		return nil, errors.New("project configuration shares the global directory. Edit global settings instead")
	}
	if !project {
		dirs = dirs[:1]
	}
	base, err := readDocuments(ctx, dirs[len(dirs)-1], false)
	if err != nil {
		return nil, err
	}
	return &Editor{Project: project, HasProject: hasProject, dirs: dirs, base: base}, nil
}

func (e *Editor) dir() string { return e.dirs[len(e.dirs)-1] }

// SavedPagerPageSize resolves the current workspace and launch overrides without restarting the session.
func (c Config) SavedPagerPageSize(ctx context.Context, cwd string) (int, error) {
	layers, err := readLayers(ctx, ConfigDirs(c.Home, cwd), "", nil)
	if err != nil {
		return 0, err
	}
	if err := layers.applyOverrides(c.Options.Overrides); err != nil {
		return 0, err
	}
	saved, err := layers.decode()
	if err != nil {
		return 0, err
	}
	if err := saved.validatePagerLines(); err != nil {
		return 0, err
	}
	return saved.TUI.PagerPageSize(), nil
}

// InheritedSettings returns the settings below the edited scope, without launch overrides.
func (e *Editor) InheritedSettings() (Config, error) {
	if !e.Project {
		return Config{}, nil
	}
	path := filepath.Join(e.dirs[0], "settings.json")
	fields, _, err := readObject(path)
	if err != nil {
		return Config{}, err
	}
	origins := make(map[string]string)
	recordOrigins(fields, "", path, origins)
	return decodeConfig(fields, origins)
}

// List returns the saved values using the same paths as -c, without credentials.
func (e *Editor) List() (map[string]any, error) {
	if e.view != nil {
		return e.view, nil
	}
	values := make(map[string]any)
	for _, name := range configFiles {
		if doc := e.base[name]; doc != nil {
			fields, err := documentFields(filepath.Join(e.dir(), name), doc)
			if err != nil {
				return nil, err
			}
			jsonmerge.Overlay(values, fields)
		}
	}
	maskCredentials(values)
	e.view = values
	return values, nil
}

func maskCredentials(values map[string]any) {
	for key, value := range values {
		nested, _ := value.(map[string]any)
		switch strings.ToLower(key) {
		case "api_key", "args":
			values[key] = "[redacted]"
		case "env", "http_headers":
			for k := range nested {
				nested[k] = "[redacted]"
			}
		default:
			maskCredentials(nested)
		}
	}
}

// Parse the same dotted and quoted names as -c, without interpreting a value as a second key.
func settingPath(key string) ([]string, error) {
	var table map[string]any
	if !strings.ContainsAny(key, "\r\n") && toml.Unmarshal([]byte("["+key+"]"), &table) == nil {
		var path []string
		for len(table) == 1 {
			for name, child := range table {
				path = append(path, name)
				table, _ = child.(map[string]any)
			}
		}
		if table != nil && len(table) == 0 && len(path) > 0 {
			return path, nil
		}
	}
	return nil, errors.New("invalid configuration key path")
}

func (e *Editor) Get(key string) (any, bool, error) {
	path, err := settingPath(key)
	if err != nil {
		return nil, false, err
	}
	fields, err := e.List()
	if err != nil {
		return nil, false, err
	}
	var value any = fields
	for _, name := range path {
		fields, _ = value.(map[string]any)
		var ok bool
		if value, ok = fields[name]; !ok {
			return nil, false, nil
		}
	}
	return value, true, nil
}

func editTarget(path []string) (string, []string) {
	switch path[0] {
	case "model_providers":
		return "models.json", append([]string{"providers"}, path[1:]...)
	case "tools":
		return "tools.json", path[1:]
	case "mcp_servers":
		return "mcp.json", path[1:]
	case "tui":
		if len(path) > 1 && path[1] == "keymap" {
			return "keybindings.json", path[2:]
		}
	}
	return "settings.json", path
}

func (e *Editor) Set(ctx context.Context, key, raw string) error {
	var value any
	if json.Valid([]byte(raw)) {
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil || value == nil {
			return errors.New("expected a non-null setting value")
		}
	} else {
		value = raw
	}
	return e.edit(ctx, key, value)
}

func (e *Editor) Unset(ctx context.Context, key string) error {
	return e.edit(ctx, key, nil)
}

func (e *Editor) edit(ctx context.Context, key string, value any) error {
	keys, err := settingPath(key)
	if err != nil {
		return err
	}
	name, path := editTarget(keys)
	lock, err := configLock(ctx, e.dir())
	if err != nil {
		return err
	}
	defer lock.Close()
	file := filepath.Join(e.dir(), name)
	current, body, err := readObject(file)
	if err != nil {
		return err
	}
	base := e.base[name]
	var conflicts []string
	changed := false
	if value == nil {
		changed = removeSetting(base, current, path, &conflicts)
	} else {
		for _, part := range slices.Backward(path) {
			value = map[string]any{part: value}
		}
		edits, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s requires an object", key)
		}
		if tui, ok := edits["tui"].(map[string]any); name == "settings.json" && ok && tui["keymap"] != nil {
			return errors.New("edit tui.keymap separately")
		}
		changed, conflicts = jsonmerge.Apply(base, current, edits)
	}
	if changed {
		if err := publishConfig(ctx, e.dirs, name, body, current); err != nil {
			return err
		}
	}
	e.base[name] = current
	e.view = nil
	return manualChanges(name, conflicts)
}

func removeSetting(base, current map[string]any, path []string, conflicts *[]string) bool {
	if len(path) == 0 {
		if len(current) == 0 {
			return false
		}
		if !reflect.DeepEqual(base, current) {
			*conflicts = append(*conflicts, "the file")
			return false
		}
		clear(current)
		return true
	}
	for _, part := range path[:len(path)-1] {
		base, _ = base[part].(map[string]any)
		current, _ = current[part].(map[string]any)
	}
	last := path[len(path)-1]
	now, ok := current[last]
	if !ok {
		return false
	}
	if before, had := base[last]; !had || !reflect.DeepEqual(before, now) {
		*conflicts = append(*conflicts, strings.Join(path, "."))
		return false
	}
	delete(current, last)
	return true
}
