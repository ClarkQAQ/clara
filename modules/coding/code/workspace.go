package coding

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"clara/internal/selected/settings/code"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/fs/host"
	"clara/pkg/tool/fs/local"
	"clara/pkg/tool/shell"
	"github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v3"
)

type Workspace struct {
	Root, Cwd string
	Native    *host.FS
}

func ResolveWorkspace(path string) (Workspace, error) {
	if filepath.VolumeName(path) != "" && !filepath.IsAbs(path) {
		return Workspace{}, fmt.Errorf("drive-relative working directory %q requires an absolute drive path", path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Workspace{}, err
	}
	cwd, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Workspace{}, err
	}
	info, err := os.Stat(cwd)
	if err != nil {
		return Workspace{}, err
	}
	if !info.IsDir() {
		return Workspace{}, fmt.Errorf("%s is not a directory", cwd)
	}
	native, err := host.New(cwd)
	return Workspace{Root: cwd, Cwd: cwd, Native: native}, err
}

type runner struct {
	workspace Workspace
	local     *shell.Local
}

func (r runner) Start(ctx context.Context, spec shell.Spec) (shell.Process, error) {
	resolved, err := r.workspace.Native.ResolvePath(spec.Workdir)
	if err != nil {
		return nil, err
	}
	cwd, err := filepath.EvalSymlinks(filepath.FromSlash(resolved.String()))
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(cwd)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("working directory is not a directory: %s", cwd)
	}
	spec.Workdir = cwd
	return r.local.Start(ctx, spec)
}

func (w Workspace) directories() []string {
	var dirs []string
	for dir := w.Cwd; ; dir = filepath.Dir(dir) {
		dirs = append(dirs, dir)
		if dir == filepath.Dir(dir) {
			break
		}
	}
	slices.Reverse(dirs)
	return dirs
}

func (w Workspace) instructionFragments(ctx context.Context, home string) ([]prompt.Fragment, error) {
	var fragments []prompt.Fragment
	var loaded []os.FileInfo
	for index, dir := range append([]string{home}, w.directories()...) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, name := range []string{"AGENTS.override.md", "AGENTS.md"} {
			path := filepath.Join(dir, name)
			info, err := os.Stat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if slices.ContainsFunc(loaded, func(other os.FileInfo) bool { return os.SameFile(info, other) }) {
				break
			}
			loaded = append(loaded, info)
			body, err := readRegularFile(path, 0)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			kind, scope := "workspace_instructions", dir
			if index == 0 {
				kind, scope = "global_instructions", "all workspaces"
			}
			fragments = append(fragments, prompt.Fragment{Kind: kind, Source: path, Scope: scope, Lifecycle: "step", Role: model.MessageRoleUser, Text: string(body)})
			break
		}
	}
	return fragments, nil
}

func (w Workspace) systemPrompt(home string, config prompt.Config) (string, error) {
	base := prompt.Base(config)
	roots := setting.ConfigDirs(home, w.Cwd)
	for _, name := range []string{"SYSTEM.md", "APPEND_SYSTEM.md"} {
		for _, dir := range slices.Backward(roots) {
			body, err := readRegularFile(filepath.Join(dir, name), 0)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", err
			}
			if text := strings.TrimSpace(string(body)); text != "" {
				if name == "SYSTEM.md" {
					base = text
				} else {
					base += "\n\n" + text
				}
			}
			break
		}
	}
	return base, nil
}

type Skill struct {
	requestID         string
	Name, Description string
	Source            string
	Enabled           bool
}

const (
	maxSkillNameBytes        = 80
	maxSkillDescriptionBytes = 1024
)

type skillHeader struct {
	RequestID   string `yaml:"clara_request_id,omitempty" toml:"clara_request_id"`
	Name        string `yaml:"name" toml:"name"`
	Description string `yaml:"description" toml:"description"`
}

func (w Workspace) skills(ctx context.Context, home string) ([]Skill, error) {
	return w.skillCatalog(ctx, home, false)
}

func (w Workspace) skillCatalog(ctx context.Context, home string, includeDisabled bool) ([]Skill, error) {
	preferences, err := readSkillPreferences(home)
	if err != nil {
		return nil, err
	}
	catalog := make(map[string]Skill)
	for _, dir := range setting.ConfigDirs(home, w.Cwd) {
		root := filepath.Join(dir, "skills")
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		storage, err := local.New(root)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			rel := entry.Name() + "/SKILL.md"
			reader, err := storage.Open(ctx, corefs.Path("/"+rel))
			if err != nil {
				continue
			}
			header, ok := parseSkill(reader)
			_ = reader.Close()
			if !ok {
				continue
			}
			resource, err := local.New(filepath.Join(root, entry.Name()))
			if err != nil {
				continue
			}
			file, err := skillFile(resource.Root())
			if err != nil {
				continue
			}
			enabled := !slices.Contains(preferences.Disabled, file)
			// Older exports are disabled unless this exact definition was enabled.
			if header.RequestID != "" {
				enabled = preferences.EnabledDrafts[file] == header.RequestID
			}
			catalog[header.Name] = Skill{Name: header.Name, Description: header.Description, Source: resource.Root(), Enabled: enabled, requestID: header.RequestID}
		}
	}
	var skills []Skill
	for _, skill := range catalog {
		if includeDisabled || skill.Enabled {
			skills = append(skills, skill)
		}
	}
	slices.SortFunc(skills, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
	return skills, nil
}

func parseSkill(body io.Reader) (skillHeader, bool) {
	lines := bufio.NewReader(body)
	first, err := lines.ReadString('\n')
	if err != nil {
		return skillHeader{}, false
	}
	delimiter := strings.TrimSpace(first)
	if delimiter != "---" && delimiter != "+++" {
		return skillHeader{}, false
	}
	var head strings.Builder
	for {
		line, err := lines.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return skillHeader{}, false
		}
		// A YAML block scalar can contain an indented delimiter.
		if strings.TrimRight(line, " \t\r\n") == delimiter {
			break
		}
		if err != nil {
			return skillHeader{}, false
		}
		head.WriteString(strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"))
		head.WriteByte('\n')
	}
	var result skillHeader
	decode := yaml.Unmarshal
	if delimiter == "+++" {
		decode = toml.Unmarshal
	}
	if err := decode([]byte(head.String()), &result); err != nil {
		return skillHeader{}, false
	}
	result.Name, result.Description = strings.TrimSpace(result.Name), strings.TrimSpace(result.Description)
	return result, result.Name != "" && len(result.Name) <= maxSkillNameBytes && result.Description != "" && len(result.Description) <= maxSkillDescriptionBytes
}

func readRegularFile(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if limit == 0 {
		return io.ReadAll(file)
	}
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s exceeds its size limit", path)
	}
	return body, err
}

func (w Workspace) toolFS() *host.FS {
	return w.Native
}
