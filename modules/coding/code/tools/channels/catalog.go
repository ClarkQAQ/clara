// Package channels assembles the per-session tool catalog for Clara Code.
package channels

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/fs/host"
	"clara/pkg/tool/mcp"
	"clara/pkg/tool/media"
	"clara/pkg/tool/ocr"
	webtool "clara/pkg/tool/web"
)

type Catalog struct {
	config setting.Config
	cloud  appwire.CloudTools
	web    []tool.Tool
	remote []appwire.CloudTool
}

func New(ctx context.Context, cfg setting.Config, extra []string) (*Catalog, error) {
	search, err := cfg.WebSearchProvider()
	if err != nil {
		return nil, err
	}
	c := &Catalog{config: cfg, cloud: cfg.CloudTools(ctx)}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	web := cfg.Tools.WebSearch
	c.web = webtool.NewSearch(search).Tools(web.FetchEnabled != nil && *web.FetchEnabled)
	for i, item := range c.web {
		c.web[i] = tool.WithTimeout(item, time.Duration(web.RequestTimeoutSeconds)*time.Second)
	}
	for _, entry := range c.cloud.Tools {
		name := entry.Info.Name
		switch {
		case name == "clara__web__search" || name == "clara__web__fetch":
			if !web.Configured() && (name != "clara__web__fetch" || setting.Enabled(web.FetchEnabled)) {
				c.web = append(c.web, c.bind(entry, name))
			}
		case strings.HasPrefix(name, "mcp__") && entry.Server != "" && entry.Binding != "":
			_, configured := cfg.MCP[entry.Server]
			if !configured && !slices.Contains(extra, entry.Server) {
				c.remote = append(c.remote, entry)
			}
		}
	}
	return c, nil
}

func (c *Catalog) remoteTool(item tool.Tool, name, binding string) tool.Tool {
	return tool.ManagedTimeout(tool.WithRun(item, func(ctx context.Context, call model.ToolCall) (tool.Result, error) {
		timeout, err := c.config.CloudToolTimeout(ctx, name, binding)
		if err != nil {
			return tool.Result{}, err
		}
		// Older Cloud catalogs can omit execution limits.
		ctx, cancel := context.WithTimeout(ctx, c.timeout(nil, timeout))
		defer cancel()
		return item.Run(ctx, call)
	}))
}

func (c *Catalog) bind(entry appwire.CloudTool, alias string) tool.Tool {
	info := entry.Info
	input, _ := json.Marshal(info.InputSchema)
	item := tool.Func(tool.Definition{Name: alias, Timeout: info.Timeout, Description: info.Description, InputSchema: input, OutputSchema: entry.OutputSchema, Effects: []tool.Effect{info.Effect}, ParallelSafe: info.Parallel}, func(ctx context.Context, in json.RawMessage) (tool.Result, error) {
		response, err := c.config.CallCloudTool(ctx, appwire.ChannelCall{Name: info.Name, Binding: entry.Binding, Input: in})
		return response.Output, err
	})
	return c.remoteTool(item, info.Name, entry.Binding)
}

func (c *Catalog) MCP(local []tool.Tool) []tool.Tool {
	if c == nil || len(c.remote) == 0 {
		return local
	}
	localNames := make([]string, len(local))
	for i, item := range local {
		localNames[i] = item.Info().Name
	}
	remoteNames := make([]string, len(c.remote))
	for i, entry := range c.remote {
		remoteNames[i] = entry.Info.Name
	}
	out := slices.Clone(local)
	for i, alias := range mcp.RemoteNames(localNames, remoteNames) {
		out = append(out, c.bind(c.remote[i], alias))
	}
	return out
}

func (c *Catalog) provider(name string, available bool) (*setting.Channel, bool) {
	if local, ok := c.config.Tools.Channels[name]; ok {
		return &local, setting.Enabled(local.Enabled)
	}
	return nil, available
}

func (c *Catalog) timeout(local *setting.Channel, remote time.Duration) time.Duration {
	if local != nil {
		remote = time.Duration(local.RequestTimeoutSeconds) * time.Second
	}
	settings := c.config.Tools
	return cmp.Or(remote, time.Duration(settings.DefaultTimeoutSeconds)*time.Second, core.DefaultToolTimeout)
}

func (c *Catalog) Tools(fs *host.FS, main bool) []tool.Tool {
	if c == nil {
		return nil
	}
	out := slices.Clone(c.web)
	runtime := workspace{catalog: c, fs: fs}
	add := func(local *setting.Channel, item tool.Tool) {
		if local == nil {
			item = c.remoteTool(item, item.Info().Name, "")
		}
		out = append(out, item)
	}
	if local, enabled := c.provider("document", c.cloud.OCRPages > 0); enabled {
		add(local, runtime.document(local))
	}
	if local, enabled := c.provider("image", c.cloud.Image); enabled {
		add(local, tool.WithTimeout(runtime.image(local), c.timeout(local, c.cloud.ImageTimeout)))
	}
	if local, enabled := c.provider("asr", c.cloud.ASR); enabled {
		add(local, runtime.asr(local))
	}
	if local, enabled := c.provider("speech", len(c.cloud.Voices) > 0); main && enabled {
		add(local, runtime.speech(local))
	}
	return out
}

func Names() []string {
	return []string{"clara__web__search", "clara__web__fetch", media.ASRName, media.ImageName, ocr.ToolName}
}

type workspace struct {
	catalog *Catalog
	fs      *host.FS
}

func (w workspace) call(ctx context.Context, name string, in any, data []byte) (appwire.ChannelResult, error) {
	args, err := json.Marshal(in)
	if err != nil {
		return appwire.ChannelResult{}, err
	}
	return w.catalog.config.CallCloudTool(ctx, appwire.ChannelCall{Name: name, Input: args, File: data})
}
