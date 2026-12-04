package desktop

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/setting"
	"clara/pkg/model"
	"connectrpc.com/connect"
	"github.com/pelletier/go-toml/v2"
)

type workspace struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path,omitempty"`
	Shared bool   `json:"shared,omitempty"`
}

const ungroupedWorkspaceID = "ungrouped"

type profile struct {
	ctx                                 context.Context
	cancel                              context.CancelFunc
	home, instance, token, device, code string
	cloud                               *url.URL
	modelKey, origin                    string
	expired                             func(*profile)

	mu        sync.Mutex
	folders   []workspace
	ungrouped workspace

	catalogMu sync.Mutex
	catalog   *v1.ListModelsResponse
	catalogAt time.Time

	codeMu sync.Mutex
	agent  *worker
}

func openProfile(parent context.Context, home, instance, token, device, code string, expire func(*profile)) (*profile, error) {
	cloud, err := url.Parse(instance)
	if err != nil {
		return nil, err
	}
	home, err = filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(home, "code"), 0700); err != nil {
		return nil, err
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return nil, err
	}
	ungrouped := workspace{ID: ungroupedWorkspaceID, Path: filepath.Join(home, "ungrouped-workspace")}
	if err := os.MkdirAll(ungrouped.Path, 0700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	p := &profile{
		ctx: ctx, cancel: cancel, home: home, instance: instance, token: token,
		device: device, code: code, cloud: cloud, modelKey: randomKey(), expired: expire, catalog: &v1.ListModelsResponse{},
		ungrouped: ungrouped,
	}
	if err := readJSON(p.foldersFile(), &p.folders); err != nil && !errors.Is(err, fs.ErrNotExist) {
		cancel()
		return nil, err
	}
	if err := readJSON(filepath.Join(home, "catalog.json"), p.catalog); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("Could not restore Desktop model catalog", "error", err)
	}
	return p, nil
}

func (p *profile) start(origin string) {
	p.origin = origin
	go p.connect()
}

func (p *profile) close() {
	p.cancel()
	p.codeMu.Lock()
	defer p.codeMu.Unlock()
	if p.agent != nil {
		p.agent.close()
		p.agent = nil
	}
	p.catalogMu.Lock()
	defer p.catalogMu.Unlock()
	_ = os.Remove(p.managedConfig())
}

func (p *profile) foldersFile() string   { return filepath.Join(p.home, "folders.json") }
func (p *profile) managedConfig() string { return filepath.Join(p.home, "models.toml") }

func (p *profile) addFolder(selected string) (workspace, error) {
	absolute, err := filepath.Abs(selected)
	if err != nil {
		return workspace{}, err
	}
	path, err := filepath.EvalSymlinks(absolute)
	if err != nil || path == p.ungrouped.Path {
		return workspace{}, fail(http.StatusNotFound, "workspace_unavailable", "The directory is unavailable")
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return workspace{}, fail(http.StatusNotFound, "workspace_unavailable", "The directory is unavailable")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, folder := range p.folders {
		if folder.Path == path {
			return folder, nil
		}
	}
	folder := workspace{ID: randomKey(), Name: filepath.Base(path), Path: path}
	next := append(slices.Clone(p.folders), folder)
	if err := writeJSON(p.foldersFile(), next); err != nil {
		return workspace{}, err
	}
	p.folders = next
	return folder, nil
}

func (p *profile) shareFolder(path string, shared bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := slices.Clone(p.folders)
	for i := range next {
		if next[i].Path != path {
			continue
		}
		next[i].Shared = shared
		if err := writeJSON(p.foldersFile(), next); err != nil {
			return err
		}
		p.folders = next
		return nil
	}
	return errWorkspace
}

var errWorkspace = fail(http.StatusNotFound, "workspace_unavailable", "The directory is unavailable")

func (p *profile) workspaces(remote bool) []workspace {
	p.mu.Lock()
	defer p.mu.Unlock()
	folders := make([]workspace, 0, len(p.folders))
	for _, folder := range p.folders {
		if folder.Path == p.ungrouped.Path || (remote && !folder.Shared) {
			continue
		}
		folders = append(folders, folder)
	}
	return folders
}

func (p *profile) refreshModels(ctx context.Context, required bool) error {
	p.catalogMu.Lock()
	defer p.catalogMu.Unlock()
	if time.Since(p.catalogAt) < 30*time.Second && (!required || len(p.catalog.GetModels()) > 0) {
		return nil
	}
	timeout := 5 * time.Second
	if !required && len(p.catalog.GetModels()) == 0 {
		timeout = 2 * time.Second
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, err := cloudClient(p.instance).ListModels(requestCtx, authorized(p.token, &v1.ListModelsRequest{}))
	if err == nil {
		p.catalog = result.Msg
		if err := writeJSON(filepath.Join(p.home, "catalog.json"), p.catalog); err != nil {
			slog.Warn("Could not cache Desktop model catalog", "error", err)
		}
	} else if connect.CodeOf(err) == connect.CodeUnauthenticated {
		go p.expired(p)
		return errSignedOut
	} else if required {
		return fail(http.StatusBadGateway, "cloud_unavailable", "Clara Cloud is unavailable")
	}
	models := make(map[string]setting.Model, len(p.catalog.GetModels()))
	for _, option := range p.catalog.GetModels() {
		efforts := make([]model.ReasoningEffort, 0, len(option.GetReasoningEfforts()))
		for _, effort := range option.GetReasoningEfforts() {
			efforts = append(efforts, model.ReasoningEffort(effort))
		}
		models[option.GetAlias()] = setting.Model{
			ID: option.GetAlias(), DisplayName: option.GetDisplayName(),
			ContextWindow: option.GetContextWindow(), MaxOutputTokens: option.GetMaxOutputTokens(),
			InputModalities: option.GetModalities(), SupportedReasoningLevels: efforts,
		}
	}
	if required && len(models) == 0 {
		return fail(http.StatusServiceUnavailable, "model_unavailable", "Clara Cloud has no enabled Agent model")
	}
	body, err := toml.Marshal(struct {
		DefaultModel  string                      `toml:"model"`
		ModelProvider string                      `toml:"model_provider"`
		Providers     map[string]setting.Provider `toml:"model_providers"`
	}{
		DefaultModel: p.catalog.GetDefaultAlias(), ModelProvider: "cloud",
		Providers: map[string]setting.Provider{"cloud": {
			Name: "Clara Cloud", BaseURL: p.origin + "/desktop-model/v1",
			WireAPI: "responses", APIKey: p.modelKey, Models: models,
		}},
	})
	if err != nil {
		return err
	}
	if err := writeFile(p.managedConfig(), body); err != nil {
		return err
	}
	if result != nil {
		p.catalogAt = time.Now()
	}
	return nil
}

func (p *profile) worker(ctx context.Context, required bool) (*worker, error) {
	if !required {
		p.codeMu.Lock()
		active := p.agent
		if active != nil && !active.exited() {
			p.codeMu.Unlock()
			return active, nil
		}
		p.codeMu.Unlock()
	}
	if err := p.refreshModels(ctx, required); err != nil {
		return nil, err
	}
	p.codeMu.Lock()
	defer p.codeMu.Unlock()
	if p.ctx.Err() != nil {
		return nil, errSignedOut
	}
	if p.agent != nil && !p.agent.exited() {
		return p.agent, nil
	}
	home := filepath.Join(p.home, "code")
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "CLARA_CODE_") {
			env = append(env, entry)
		}
	}
	p.agent = nil
	active, err := startWorker(ctx, p.ctx, p.code, home, p.managedConfig(), p.ungrouped.Path, append(env, "CLARA_CODE_HOME="+home))
	if err != nil {
		return nil, err
	}
	p.agent = active
	return active, nil
}
