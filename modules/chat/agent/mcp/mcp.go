package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/chat/cloud/roles"
	"clara/pkg/tool"
	"clara/pkg/tool/mcp"
)

type Run struct {
	channels *toolchannel.Service
	account  string
	Plan     bool
	Items    map[string]mcpItem
	Names    []string
	clients  map[string]*mcpClient
}

type mcpClient struct {
	mu       sync.Mutex
	remote   *mcp.Remote
	revision int64
}

type mcpItem struct {
	ID, Service, Alias string
	timeout            time.Duration
	toolchannel.MCPTool
}

// Pin the service, operation and schema across run recovery.
func McpName(id string, t toolchannel.MCPTool) string {
	signature := fmt.Sprintf("%s\x00%s\x00%s\x00%t\x00%s", id, t.Name, t.Description, t.ReadOnly, t.InputSchema)
	signature += "\x00" + t.Operation
	if len(t.OutputSchema) > 0 {
		signature += "\x00" + string(t.OutputSchema)
	}
	key := sha256.Sum256([]byte(signature))
	return "mcp__" + base64.RawURLEncoding.EncodeToString(key[:])
}

func New(channels *toolchannel.Service, account string, catalog []toolchannel.Channel) *Run {
	if len(catalog) == 0 {
		return nil
	}
	r := &Run{channels: channels, account: account, Items: map[string]mcpItem{}, clients: map[string]*mcpClient{}}
	var entries []mcp.Name
	for _, c := range catalog {
		r.clients[c.ID] = new(mcpClient)
		timeout := c.EffectiveLimits().MCPTimeout
		for _, t := range c.MCPTools {
			name := McpName(c.ID, t)
			r.Names = append(r.Names, name)
			r.Items[name] = mcpItem{ID: c.ID, Service: c.Name, timeout: timeout, MCPTool: t}
			entries = append(entries, mcp.Name{ServerID: c.ID, Server: c.Name, Name: t.Name})
		}
	}
	for i, alias := range mcp.Names(entries) {
		id := r.Names[i]
		item := r.Items[id]
		item.Alias = alias
		r.Items[id] = item
	}
	return r
}

// Keep names bound to their original service and signature across a run
// restart. A changed subscription can remove a tool, but another service
// with the same display name must never inherit its pending calls.
func (r *Run) Pin(bindings *map[string]string) {
	if (*bindings) == nil {
		(*bindings) = make(map[string]string, len(r.Names))
		for _, id := range r.Names {
			(*bindings)[id] = r.Items[id].Alias
		}
		return
	}
	r.Names = slices.DeleteFunc(r.Names, func(id string) bool {
		alias, ok := (*bindings)[id]
		if !ok {
			delete(r.Items, id)
			return true
		}
		item := r.Items[id]
		item.Alias = alias
		r.Items[id] = item
		return false
	})
}

func (r *Run) Close() {
	if r == nil {
		return
	}
	for _, c := range r.clients {
		c.mu.Lock()
		c.discard()
		c.mu.Unlock()
	}
}

func (c *mcpClient) discard() {
	if c.remote != nil {
		_ = c.remote.Close()
		c.remote = nil
	}
}

func (r *Run) Allowed(role roles.Role) []string {
	if r == nil {
		return nil
	}
	if !r.Plan && (!role.Subagent() || role == roles.GeneralRole) {
		return r.Names
	}
	var names []string
	for _, name := range r.Names {
		if r.Items[name].ReadOnly {
			names = append(names, name)
		}
	}
	return names
}

func (r *Run) AppendTools(items []tool.Tool, role roles.Role) []tool.Tool {
	for _, id := range r.Allowed(role) {
		items = append(items, r.Binding(id, r.Items[id].Alias))
	}
	return items
}

func (r *Run) Binding(id, name string) tool.Tool {
	entry := r.Items[id]
	effect := tool.EffectOther
	if entry.ReadOnly {
		effect = tool.EffectRead
	}
	def := tool.Definition{Name: name, Timeout: entry.timeout, Description: "[" + entry.Service + " · " + entry.Name + "] " + entry.Description, InputSchema: entry.InputSchema, OutputSchema: mcp.ResultSchema(entry.OutputSchema), Effects: []tool.Effect{effect}}
	if entry.Operation != "" {
		def.OutputSchema = entry.OutputSchema
	}
	return tool.ManagedTimeout(tool.Func(def, func(ctx context.Context, args json.RawMessage) (tool.Result, error) {
		return r.Invoke(ctx, id, entry, args)
	}))
}

func (r *Run) Invoke(ctx context.Context, name string, entry mcpItem, args json.RawMessage) (tool.Result, error) {
	client := r.clients[entry.ID]
	client.mu.Lock()
	defer client.mu.Unlock()
	channel, current, err := r.channels.ResolveMCP(ctx, r.account, entry.ID, entry.Name)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	if McpName(channel.ID, current) != name {
		return tool.ErrorResult("The MCP tool definition changed. Refresh the tool catalog."), nil
	}
	ctx, cancel := context.WithTimeout(ctx, channel.EffectiveLimits().MCPTimeout)
	defer cancel()
	charge, err := r.channels.StartMCP(ctx, r.account, channel, current)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	if client.revision != channel.Revision {
		client.discard()
	}
	if client.remote == nil {
		client.remote, err = channel.DialMCP(ctx)
		client.revision = channel.Revision
	}
	var result tool.Result
	if err == nil {
		if current.Operation != "" {
			result, err = client.remote.Helper(ctx, entry.Service, current.Operation, args)
		} else {
			result, err = client.remote.Call(ctx, current.Name, args)
		}
		if err != nil && ctx.Err() != nil {
			err = ctx.Err()
		}
	}
	var quantity int64
	switch {
	case err != nil:
		if client.remote != nil {
			client.discard()
			result = tool.ErrorResult("MCP call interrupted. Do not replay a potentially completed action. " + err.Error())
		} else {
			result = tool.ErrorResult(err.Error())
		}
	case result.IsError:
		err = errors.New("MCP tool reported an error")
		if result.Content == "" {
			result.Content = err.Error()
		}
	default:
		quantity = 1
	}
	if finishErr := charge.Finish(ctx, quantity, err); finishErr != nil {
		return tool.ErrorResult("MCP settlement failed. Do not repeat the tool call. " + finishErr.Error()), nil
	}
	return result, nil
}
