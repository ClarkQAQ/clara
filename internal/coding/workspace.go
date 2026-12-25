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

	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
	"clara/pkg/tool/fs/host"
	"clara/pkg/tool/fs/local"
	"clara/pkg/tool/fs/mount"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v3"
)

type Workspace struct {
	Root, Cwd string
	Git       bool
	FS        *local.FS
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
	root := cwd
	git := false
	for dir := cwd; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			root, git = dir, true
			break
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	storage, err := local.New(root)
	if err != nil {
		return Workspace{}, err
	}
	native, err := host.New(cwd)
	return Workspace{Root: root, Cwd: cwd, Git: git, FS: storage, Native: native}, err
}

func (w Workspace) Branch(ctx context.Context) string {
	if !w.Git || ctx.Err() != nil {
		return ""
	}
	repo, err := openGit(w.Root)
	if err != nil {
		return ""
	}
	head, err := repo.Reference(plumbing.HEAD, false)
	if err != nil || ctx.Err() != nil {
		return ""
	}
	if head.Type() == plumbing.SymbolicReference {
		return head.Target().Short()
	}
	return head.Hash().String()[:7]
}

type runner struct {
	workspace Workspace
	local     *tool.Local
}

func (r runner) Start(ctx context.Context, spec tool.Spec) (tool.Process, error) {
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
		if dir == w.Root || dir == filepath.Dir(dir) {
			break
		}
	}
	slices.Reverse(dirs)
	return dirs
}

func (w Workspace) instructionFragments(ctx context.Context, home string) ([]prompt.Fragment, error) {
	var fragments []prompt.Fragment
	for index, dir := range append([]string{home}, w.directories()...) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, name := range []string{"AGENTS.override.md", "AGENTS.md"} {
			path := filepath.Join(dir, name)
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

func (w Workspace) skills(ctx context.Context, home string) ([]Skill, []model.AgentTool, error) {
	return w.skillCatalog(ctx, home, enabledSkills)
}

type skillView uint8

const (
	enabledSkills skillView = iota
	managedSkills
	allSkillDefinitions
)

func (w Workspace) skillCatalog(ctx context.Context, home string, view skillView) ([]Skill, []model.AgentTool, error) {
	preferences, err := readSkillPreferences(home)
	if err != nil {
		return nil, nil, err
	}
	roots := []string{filepath.Join(home, "skills")}
	for _, dir := range w.directories() {
		roots = append(roots, filepath.Join(dir, ".agents", "skills"))
	}
	mounted := mount.New()
	paths := map[string]corefs.Path{}
	var skills []Skill
	catalog := map[string]Skill{}
	resources := map[string]*local.FS{}
	for index, root := range roots {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		entries, err := os.ReadDir(root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		storage, err := local.New(root)
		if err != nil {
			return nil, nil, err
		}
		prefix := fmt.Sprintf("/skills-%d", index)
		if err := mounted.Mount(corefs.Path(prefix), storage); err != nil {
			return nil, nil, err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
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
			if header.RequestID != "" {
				enabled = preferences.EnabledDrafts[file] == header.RequestID
			}
			skill := Skill{Name: header.Name, Description: header.Description, Source: resource.Root(), Enabled: enabled, requestID: header.RequestID}
			// A saved personal draft can later be shadowed by a project skill.
			if view == allSkillDefinitions {
				skills = append(skills, skill)
				continue
			}
			catalog[header.Name] = skill
			resources[header.Name] = resource
			paths[header.Name] = corefs.Path(prefix + "/" + rel)
		}
	}
	for _, skill := range catalog {
		if view == managedSkills || skill.Enabled {
			skills = append(skills, skill)
		}
		if !skill.Enabled {
			delete(paths, skill.Name)
			delete(resources, skill.Name)
		}
	}
	slices.SortFunc(skills, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
	return skills, skillReaders(mounted, paths, resources), nil
}

// A new skill changes the input catalog, never the model's tool definitions.
// Resolve the current reader only when a tool is actually called.
type skillReader struct {
	model.AgentTool
	workspace Workspace
	home      string
}

func (r skillReader) Run(ctx context.Context, call model.ToolCall) (model.ToolResponse, error) {
	_, readers, err := r.workspace.skills(ctx, r.home)
	if err != nil {
		return model.ToolResponse{}, err
	}
	for _, reader := range readers {
		if reader.Info().Name == r.Info().Name {
			return reader.Run(ctx, call)
		}
	}
	return model.ToolResponse{}, errors.New("unknown skill reader")
}

func skillReaders(mounted corefs.Reader, paths map[string]corefs.Path, resources map[string]*local.FS) []model.AgentTool {
	resourceTool := tool.Func(tool.Definition{Name: "read_skill_resource", Description: "Read a text resource relative to an available skill directory. Use name and path from the skill instructions.", Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true},
		func(ctx context.Context, in struct {
			Name string `json:"name"`
			Path string `json:"path"`
		},
		) (tool.Result, error) {
			storage, ok := resources[in.Name]
			if !ok {
				return tool.ErrorResult("unknown skill"), nil
			}
			if filepath.IsAbs(in.Path) {
				return tool.ErrorResult("resource path must be relative to the skill directory"), nil
			}
			path, err := corefs.Clean(in.Path)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			info, err := storage.Stat(ctx, path)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			if !info.Mode.IsRegular() || info.Size > 256<<10 {
				return tool.ErrorResult("resource must be a text file smaller than 256 KiB"), nil
			}
			body, err := storage.ReadFile(ctx, path, 256<<10)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			if strings.ContainsRune(string(body), 0) {
				return tool.ErrorResult("resource is binary"), nil
			}
			return tool.TextResult(string(body)), nil
		})
	return []model.AgentTool{tool.ReadSkill(mounted, paths), resourceTool}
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

func projectForPath(value string) (string, bool, error) {
	info, err := os.Stat(value)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	if err != nil || !info.IsDir() {
		value = filepath.Dir(value)
	}
	for dir := value; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", false, err
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return filepath.VolumeName(value) + string(filepath.Separator), false, nil
}

func (w Workspace) targetRules(ctx context.Context, target corefs.Path) (string, error) {
	real, err := w.Native.RealPath(ctx, target)
	if err != nil {
		return "", err
	}
	root, _, err := projectForPath(filepath.FromSlash(real.String()))
	if err != nil {
		return "", err
	}
	return corefs.InstructionsFrom(ctx, w.Native, corefs.Path(filepath.ToSlash(root)), real)
}
