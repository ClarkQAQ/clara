package deviceagent

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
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

type profile struct {
	ctx                                 context.Context
	cancel                              context.CancelCauseFunc
	home, instance, token, device, code string
	cloud                               *url.URL
	modelKey, origin                    string

	calls     sync.WaitGroup
	receiptMu sync.Mutex

	catalogMu sync.Mutex
	catalog   *v1.ListModelsResponse
	catalogAt time.Time

	codeMu sync.Mutex
	agent  *worker
}

func openProfile(parent context.Context, home, instance, token, device, code string) (*profile, error) {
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
	ctx, cancel := context.WithCancelCause(parent)
	p := &profile{
		ctx: ctx, cancel: cancel, home: home, instance: instance, token: token,
		device: device, code: code, cloud: cloud, modelKey: randomKey(), catalog: &v1.ListModelsResponse{},
	}
	if err := readJSON(filepath.Join(home, "catalog.json"), p.catalog); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("Could not restore device model catalog", "error", err)
	}
	return p, nil
}

func (p *profile) close() {
	p.cancel(context.Canceled)
	p.calls.Wait()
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

func (p *profile) managedConfig() string { return filepath.Join(p.home, "models.toml") }

var errWorkspace = fail("workspace_unavailable", "The directory is unavailable")

func readFolders(home string) ([]workspace, error) {
	var folders []workspace
	err := readJSON(filepath.Join(home, "folders.json"), &folders)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return folders, err
}

func setFolderShared(home, path string, shared bool) error {
	if path == "" {
		return errWorkspace
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		if shared {
			return errWorkspace
		}
		resolved = absolute
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		return err
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return err
	}
	if shared {
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() || resolved == filepath.Join(home, "ungrouped-workspace") {
			return errWorkspace
		}
	}
	folders, err := readFolders(home)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(folders, func(folder workspace) bool { return folder.Path == resolved })
	if i < 0 {
		if !shared {
			return nil
		}
		folders = append(folders, workspace{ID: randomKey(), Name: filepath.Base(resolved), Path: resolved, Shared: true})
	} else {
		if folders[i].Shared == shared {
			return nil
		}
		folders[i].Shared = shared
	}
	return writeJSON(filepath.Join(home, "folders.json"), folders)
}

func (p *profile) workspaces() ([]workspace, error) {
	folders, err := readFolders(p.home)
	if err != nil {
		return nil, err
	}
	shared := make([]workspace, 0, len(folders))
	for _, folder := range folders {
		if folder.Shared && folder.Path != filepath.Join(p.home, "ungrouped-workspace") {
			shared = append(shared, folder)
		}
	}
	return shared, nil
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
			slog.Warn("Could not cache device model catalog", "error", err)
		}
	} else if connect.CodeOf(err) == connect.CodeUnauthenticated {
		p.cancel(ErrSignedOut)
		return ErrSignedOut
	} else if required {
		return fail("cloud_unavailable", "Clara Cloud is unavailable")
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
		return fail("model_unavailable", "Clara Cloud has no enabled Agent model")
	}
	body, err := toml.Marshal(struct {
		DefaultModel  string                      `toml:"model"`
		ModelProvider string                      `toml:"model_provider"`
		Providers     map[string]setting.Provider `toml:"model_providers"`
	}{
		DefaultModel: p.catalog.GetDefaultAlias(), ModelProvider: "cloud",
		Providers: map[string]setting.Provider{"cloud": {
			Name: "Clara Cloud", BaseURL: p.origin + "/v1",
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
		return nil, ErrSignedOut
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
	active, err := startWorker(ctx, p.ctx, p.code, home, p.managedConfig(), append(env, "CLARA_CODE_HOME="+home))
	if err != nil {
		return nil, err
	}
	p.agent = active
	return active, nil
}
