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
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/tool/mcp"
)

const mcpSearchName = "mcp_search"

type mcpRun struct {
	channels *toolchannel.Service
	account  string
	plan     bool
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
	id, service, alias string
	toolchannel.MCPTool
}

// Legacy IDs also pin a tool signature for dispatch under its script name.
func mcpName(id string, t toolchannel.MCPTool) string {
	signature := fmt.Sprintf("%s\x00%s\x00%s\x00%t\x00%s", id, t.Name, t.Description, t.ReadOnly, t.InputSchema)
	if len(t.OutputSchema) > 0 {
		signature += "\x00" + string(t.OutputSchema)
	}
	key := sha256.Sum256([]byte(signature))
	return "mcp__" + base64.RawURLEncoding.EncodeToString(key[:])
}

func newMCPRun(channels *toolchannel.Service, account string, catalog []toolchannel.Channel) *mcpRun {
	if len(catalog) == 0 {
		return nil
	}
	r := &mcpRun{channels: channels, account: account, items: map[string]mcpItem{}, clients: map[string]*mcpClient{}}
	var entries []tool.MCPName
	for _, c := range catalog {
		r.clients[c.ID] = new(mcpClient)
		for _, t := range c.MCPTools {
			name := mcpName(c.ID, t)
			r.names = append(r.names, name)
			r.items[name] = mcpItem{id: c.ID, service: c.Name, MCPTool: t}
			entries = append(entries, tool.MCPName{ServerID: c.ID, Server: c.Name, Name: t.Name})
		}
	}
	for i, alias := range tool.MCPNames(entries) {
		id := r.names[i]
		item := r.items[id]
		item.alias = alias
		r.items[id] = item
	}
	return r
}

// Keep names bound to their original service and signature across a run
// restart. A changed subscription can remove a tool, but another service
// with the same display name must never inherit its pending calls.
func (r *mcpRun) pin(state *checkpoint) {
	if state.MCPBindings == nil {
		state.MCPBindings = make(map[string]string, len(r.names))
		for _, id := range r.names {
			state.MCPBindings[id] = r.items[id].alias
		}
		return
	}
	r.names = slices.DeleteFunc(r.names, func(id string) bool {
		alias, ok := state.MCPBindings[id]
		if !ok {
			delete(r.items, id)
			return true
		}
		item := r.items[id]
		item.alias = alias
		r.items[id] = item
		return false
	})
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
	if !r.plan && (!role.subagent() || role == generalRole) {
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
	search := tool.Func(tool.Definition{Name: mcpSearchName, OutputSchema: tool.TextSchema(), Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true,
		Description: "Find available MCP tools by service, tool name, or description. Use an empty query to browse. Use the returned names directly in Code Mode. You can also browse each service with api(namespace). Continue large lists with read_output. Search does not invoke the service."},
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
				if query == name || query == item.alias {
					found = []string{name}
					break
				}
				if strings.Contains(strings.ToLower(item.service+" "+item.Name+" "+item.alias+" "+item.Description), term) {
					found = append(found, name)
				}
			}
			switch len(found) {
			case 0:
				return tool.TextResult("No matching MCP tools."), nil
			case 1:
				name := found[0]
				item := r.items[name]
				result := tool.TextResult(fmt.Sprintf("Loaded %s · %s as %s.", item.service, item.Name, item.alias))
				return model.WithResponseMetadata(result, mcpSelection{Name: item.alias}), nil
			}
			var list strings.Builder
			fmt.Fprintf(&list, "%d matches.\n", len(found))
			for _, name := range found {
				item := r.items[name]
				fmt.Fprintf(&list, "%s  %s · %s  %s\n", item.alias, item.service, item.Name, item.Description)
			}
			return tool.TextResult(list.String()), nil
		})
	items = append(items, search)
	for _, id := range names {
		items = append(items, r.binding(id, r.items[id].alias))
	}
	return items
}

func mcpSelections(history []model.Message) []string {
	var names []string
	for _, msg := range core.NestedMessages(history[prompt.ActiveTurn(history):]) {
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

// Compaction carries selections, never definitions or access.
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
	// Previous Cloud versions returned opaque tool IDs to scripts. Restore
	// those names only for the turn that selected them, without listing a
	// second copy of the tool or changing its signature and access checks.
	for _, id := range mcpSelections(history) {
		entry, ok := r.items[id]
		if !ok || (r.plan || role.subagent() && role != generalRole) && !entry.ReadOnly {
			continue
		}
		index := slices.IndexFunc(items, func(t tool.Tool) bool { return t.Info().Name == entry.alias || t.Info().Name == id })
		if index < 0 {
			items = append(slices.Clip(items), r.binding(id, id))
		} else if items[index].Info().Name != id {
			items = slices.Clone(items)
			items[index] = r.binding(id, id)
		}
	}
	return items
}

func (r *mcpRun) binding(id, name string) tool.Tool {
	entry := r.items[id]
	effect := tool.EffectOther
	if entry.ReadOnly {
		effect = tool.EffectRead
	}
	def := tool.Definition{Name: name, Description: "[" + entry.service + " · " + entry.Name + "] " + entry.Description, InputSchema: entry.InputSchema, OutputSchema: tool.MCPResultSchema(entry.OutputSchema), Effects: []tool.Effect{effect}}
	return tool.Func(def, func(ctx context.Context, args json.RawMessage) (tool.Result, error) {
		return r.invoke(ctx, id, entry, args)
	})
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
