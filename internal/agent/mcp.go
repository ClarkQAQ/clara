package agent

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"clara/internal/toolchannel"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/mcp"
)

const mcpSearchName = "mcp_search"

type mcpRun struct {
	channels *toolchannel.Service
	account  string
	items    map[string]mcpItem
	names    []string
	clients  map[string]*mcpClient
}

type mcpClient struct {
	mu       sync.Mutex
	remote   *mcp.Remote
	revision int64
}

type mcpItem struct {
	id, service string
	toolchannel.MCPTool
}

// A changed signature must be searched again before it can be dispatched.
func mcpName(id string, t toolchannel.MCPTool) string {
	key := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%t\x00%s", id, t.Name, t.Description, t.ReadOnly, t.InputSchema)))
	return "mcp__" + base64.RawURLEncoding.EncodeToString(key[:])
}

func newMCPRun(channels *toolchannel.Service, account string, catalog []toolchannel.Channel) *mcpRun {
	if len(catalog) == 0 {
		return nil
	}
	r := &mcpRun{channels: channels, account: account, items: map[string]mcpItem{}, clients: map[string]*mcpClient{}}
	for _, c := range catalog {
		r.clients[c.ID] = new(mcpClient)
		for _, t := range c.MCPTools {
			name := mcpName(c.ID, t)
			r.names = append(r.names, name)
			r.items[name] = mcpItem{c.ID, c.Name, t}
		}
	}
	return r
}

func (r *mcpRun) close() {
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

func (r *mcpRun) allowed(role agentRole) []string {
	if r == nil || role == pdfRole {
		return nil
	}
	if !role.subagent() || role == generalRole {
		return r.names
	}
	var names []string
	for _, name := range r.names {
		if r.items[name].ReadOnly {
			names = append(names, name)
		}
	}
	return names
}

type mcpSelection struct {
	Name string `json:"mcp_tool"`
}

func (r *mcpRun) appendSearch(items []tool.Tool, role agentRole) []tool.Tool {
	names := r.allowed(role)
	if len(names) == 0 {
		return items
	}
	search := tool.Func(tool.Definition{Name: mcpSearchName, Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
		Description: "Find available MCP tools by service, tool name, or description. Use an empty query to browse. One match loads its definition for the next step. For multiple matches, search again with the exact returned ID. Continue large lists with read_output. Search does not invoke the service."},
		func(ctx context.Context, in struct {
			Query string `json:"query"`
		}) (tool.Result, error) {
			query := strings.TrimSpace(in.Query)
			term := strings.ToLower(query)
			var found []string
			for _, name := range names {
				item := r.items[name]
				if tool.InPlanMode(ctx) && !item.ReadOnly {
					continue
				}
				if query == name {
					found = []string{name}
					break
				}
				if strings.Contains(strings.ToLower(item.service+" "+item.Name+" "+item.Description), term) {
					found = append(found, name)
				}
			}
			switch len(found) {
			case 0:
				return tool.TextResult("No matching MCP tools."), nil
			case 1:
				name := found[0]
				item := r.items[name]
				result := tool.TextResult(fmt.Sprintf("Loaded %s · %s as %s.", item.service, item.Name, name))
				return model.WithResponseMetadata(result, mcpSelection{Name: name}), nil
			}
			var list strings.Builder
			fmt.Fprintf(&list, "%d matches. Search again by ID to load a tool.\n", len(found))
			for _, name := range found {
				item := r.items[name]
				fmt.Fprintf(&list, "%s  %s · %s  %s\n", name, item.service, item.Name, item.Description)
			}
			return tool.TextResult(list.String()), nil
		})
	return append(items, search)
}

func mcpSelections(history []model.Message) []string {
	var names []string
	for _, msg := range history[prompt.ActiveTurn(history):] {
		if msg.Metadata != nil && msg.Metadata.Kind == "handoff" {
			names = append(names, msg.Metadata.LoadedTools...)
		}
		if msg.Role != model.MessageRoleTool {
			continue
		}
		for _, part := range msg.Content {
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok || result.ClientMetadata == "" {
				continue
			}
			var selection mcpSelection
			if json.Unmarshal([]byte(result.ClientMetadata), &selection) == nil && selection.Name != "" && !slices.Contains(names, selection.Name) {
				names = append(names, selection.Name)
			}
		}
	}
	return names
}

// Compaction removes tool exchanges. Carry only opaque IDs, never definitions or access.
func retainMCPSelections(history, compacted []model.Message) {
	for _, msg := range compacted {
		if msg.Metadata != nil && msg.Metadata.Kind == "handoff" {
			msg.Metadata.LoadedTools = mcpSelections(history)
			return
		}
	}
}

func (r *mcpRun) loaded(items []tool.Tool, history []model.Message, role agentRole) []tool.Tool {
	if r == nil || role == pdfRole {
		return items
	}
	items = slices.Clip(items)
	for _, name := range mcpSelections(history) {
		entry, ok := r.items[name]
		if !ok || role.subagent() && role != generalRole && !entry.ReadOnly {
			continue
		}
		effect := tool.EffectOther
		if entry.ReadOnly {
			effect = tool.EffectRead
		}
		def := tool.Definition{Name: name, Description: "[" + entry.service + " · " + entry.Name + "] " + entry.Description, InputSchema: entry.InputSchema, Effects: []tool.Effect{effect}}
		items = append(items, tool.Func(def, func(ctx context.Context, args json.RawMessage) (tool.Result, error) {
			return r.invoke(ctx, name, entry, args)
		}))
	}
	return items
}

func (r *mcpRun) invoke(ctx context.Context, name string, entry mcpItem, args json.RawMessage) (tool.Result, error) {
	client := r.clients[entry.id]
	client.mu.Lock()
	defer client.mu.Unlock()
	channel, current, err := r.channels.ResolveMCP(ctx, r.account, entry.id, entry.Name)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	if mcpName(channel.ID, current) != name {
		return tool.ErrorResult("The MCP tool definition changed. Search again."), nil
	}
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
		result, err = client.remote.Call(ctx, current.Name, args)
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
