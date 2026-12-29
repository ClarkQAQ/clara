package setting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"clara/pkg/appwire"
)

// RefreshCloudLogin keeps local model selection independent of Cloud model availability.
func (c Config) RefreshCloudLogin(ctx context.Context) (Config, error) {
	return c.loadCloud(ctx, false)
}

// CloudTools refreshes the account catalog independently of the selected model.
func (c Config) CloudTools(ctx context.Context) appwire.CloudTools {
	if c.Options.SkipCloud || !c.CloudLoggedIn() {
		return appwire.CloudTools{}
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, c.Timeouts.HTTP())
	defer cancel()
	var catalog appwire.CloudTools
	err := c.toolRequest(ctx, nil, &catalog)
	if parent.Err() != nil || c.CloudChanged() {
		return appwire.CloudTools{}
	}
	if err != nil {
		return cachedCatalog[appwire.CloudTools](c.Home, c.cloudSession, "tools-store.json")
	}
	if err := saveCatalog(ctx, c.Home, c.cloudSession, "tools-store.json", catalog); err != nil {
		if errors.Is(err, errCloudChanged) || errors.Is(err, ErrCloudLogin) || parent.Err() != nil {
			return appwire.CloudTools{}
		}
		slog.Warn("Could not save Cloud tool catalog", "error", err)
	}
	return catalog
}

// CloudToolTimeout reads a fresh snapshot before file I/O. Cached catalog
// entries are only for discovery and never impose execution deadlines.
func (c Config) CloudToolTimeout(ctx context.Context, name, binding string) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeouts.HTTP())
	defer cancel()
	var catalog appwire.CloudTools
	if err := c.toolRequest(ctx, nil, &catalog); err != nil {
		return 0, err
	}
	return catalog.Timeout(name, binding), nil
}

func (c Config) CallCloudTool(ctx context.Context, call appwire.ChannelCall) (appwire.ChannelResult, error) {
	var out appwire.ChannelResult
	if c.Options.SkipCloud || !c.CloudLoggedIn() {
		return out, ErrCloudLogin
	}
	err := c.toolRequest(ctx, &call, &out)
	if len(out.ScriptValue) > 0 {
		out.Output.ScriptValue = out.ScriptValue
	}
	return out, err
}

func (c Config) toolRequest(ctx context.Context, call *appwire.ChannelCall, out any) error {
	method := http.MethodGet
	var body io.Reader
	if call != nil {
		data, err := json.Marshal(call)
		if err != nil {
			return err
		}
		method, body = http.MethodPost, bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cloudSession.Instance+"/api/desktop/tools", body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if call != nil {
		req.Header.Set(appwire.ToolNameHeader, call.Name)
		req.Header.Set(appwire.ToolBindingHeader, call.Binding)
	}
	resp, err := (cloudClient{c.Home, c.cloudSession}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		return fmt.Errorf("request to Cloud tool failed (%s): %s", resp.Status, strings.TrimSpace(string(data)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
