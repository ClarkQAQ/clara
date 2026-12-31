package toolchannel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	row "clara/ent/cloud/toolchannel"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/pkg/tool/mcp"
	"golang.org/x/net/http/httpguts"
)

type MCPTool struct {
	Operation    string          `json:"-"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	InputSchema  json.RawMessage `json:"input_schema"`
	OutputSchema json.RawMessage `json:"output_schema,omitempty"`
	ReadOnly     bool            `json:"read_only,omitempty"`
	Enabled      bool            `json:"enabled"`
	Price        string          `json:"price,omitempty"`
}

func (c Channel) validMCPConnection() bool {
	u, err := url.Parse(c.Endpoint)
	return c.Kind == MCP && c.Provider == MCP && (c.MCPTransport == "streamable_http" || c.MCPTransport == "sse") &&
		err == nil && u.Hostname() != "" && u.Fragment == "" && (u.Scheme == "http" || u.Scheme == "https")
}

func (c Channel) normalizeMCP() error {
	if !c.validMCPConnection() {
		return ErrInvalid
	}
	// Helpers are derived at discovery time and never persisted as native tools.
	c.MCPTools = slices.DeleteFunc(slices.Clone(c.MCPTools), func(t MCPTool) bool { return t.Operation != "" })
	seen := make(map[string]bool, len(c.MCPTools))
	for _, item := range c.MCPTools {
		var schema, output map[string]json.RawMessage
		if strings.TrimSpace(item.Name) == "" || seen[item.Name] || json.Unmarshal(item.InputSchema, &schema) != nil || schema == nil ||
			len(item.OutputSchema) > 0 && (json.Unmarshal(item.OutputSchema, &output) != nil || output == nil) ||
			item.Price != "" && !billing.ValidTokenPrice(item.Price) {
			return ErrInvalid
		}
		seen[item.Name] = true
	}
	return nil
}

func mcpHeaders(raw string) (map[string]string, error) {
	if raw == "" {
		return nil, nil
	}
	var headers map[string]string
	if json.Unmarshal([]byte(raw), &headers) != nil {
		return nil, ErrInvalid
	}
	out := make(map[string]string, len(headers))
	for name, value := range headers {
		name = http.CanonicalHeaderKey(name)
		if _, ok := out[name]; ok || !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
			return nil, ErrInvalid
		}
		out[name] = value
	}
	return out, nil
}

func (c Channel) DialMCP(ctx context.Context) (*mcp.Remote, error) {
	if !c.validMCPConnection() {
		return nil, ErrInvalid
	}
	headers, err := mcpHeaders(c.Secret)
	if err != nil {
		return nil, err
	}
	return mcp.DialRemote(ctx, c.Endpoint, headers, c.MCPTransport == "sse")
}

// DiscoverMCP uses draft settings without changing the published catalog.
func (s *Service) DiscoverMCP(ctx context.Context, c Channel, key *string, testOnly bool) ([]MCPTool, error) {
	if key != nil {
		c.Secret = *key
	} else if c.ID != "" {
		r, err := s.Wallet.DB.ToolChannel.Get(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if r.Kind != MCP || r.Revision != c.Revision {
			return nil, ErrChanged
		}
		c.HasSecret = len(r.Credentials) > 0
		if err := s.open(&c, r); err != nil {
			return nil, err
		}
	}
	conn, err := c.DialMCP(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if testOnly {
		return nil, nil
	}
	tools, err := conn.Tools(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]MCPTool, 0, len(tools))
	for _, t := range tools {
		items = append(items, MCPTool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema, OutputSchema: t.OutputSchema, ReadOnly: t.ReadOnly, Enabled: true})
	}
	return items, nil
}

// Built-in resource and prompt operations share the channel's default rate.
// Keep native tools and their names intact, including disabled entries.
func (c Channel) publishedMCPTools() []MCPTool {
	alias := func(name string) string {
		return mcp.Names([]mcp.Name{{Server: c.Name, Name: name}})[0]
	}
	used := map[string]bool{}
	var out []MCPTool
	for _, item := range c.MCPTools {
		used[alias(item.Name)] = true
		if item.Enabled {
			out = append(out, item)
		}
	}
	helpers := mcp.Helpers(c.Name, nil, func(name string) string { return name })
	for _, item := range helpers {
		info := item.Info()
		name := info.Name
		for used[alias(name)] {
			name = "clara_" + name
		}
		used[alias(name)] = true
		input, _ := json.Marshal(info.InputSchema)
		out = append(out, MCPTool{Name: name, Operation: info.Name, Description: info.Description, InputSchema: input, OutputSchema: info.OutputSchema, Enabled: true, ReadOnly: true})
	}
	return out
}

// MCPChannels projects enabled tools without opening credentials.
func MCPChannels(ctx context.Context, db *ent.Client, all bool, ids []string) ([]Channel, error) {
	if !all && len(ids) == 0 {
		return nil, nil
	}
	q := db.ToolChannel.Query().Where(row.KindEQ(MCP))
	if !all {
		q.Where(row.IDIn(ids...))
	}
	rows, err := q.Order(ent.Asc(row.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	var out []Channel
	for _, r := range rows {
		c, err := decode(r)
		if err != nil {
			return nil, err
		}
		if !c.Enabled {
			continue
		}
		c.MCPTools = c.publishedMCPTools()
		if len(c.MCPTools) > 0 {
			out = append(out, c)
		}
	}
	return out, nil
}

// AvailableForRun projects built-in channels and MCP tools from the same subscription.
func (s *Service) AvailableForRun(ctx context.Context, account string) (map[string]Channel, []Channel, error) {
	rights, err := s.rights(ctx, account)
	if err != nil || s == nil {
		return nil, nil, err
	}
	channels, err := s.selected(ctx, rights, "")
	if err != nil {
		return nil, nil, err
	}
	catalog, err := MCPChannels(ctx, s.Wallet.DB.Client, rights.AllMCPServices, rights.MCPChannelIDs)
	defaults := s.Settings.Limits()
	for i := range catalog {
		catalog[i].defaults = &defaults
	}
	return channels, catalog, err
}

func (s *Service) ResolveMCP(ctx context.Context, account, id, name string) (Channel, MCPTool, error) {
	rights, err := s.rights(ctx, account)
	if err != nil {
		return Channel{}, MCPTool{}, err
	}
	if !rights.AllMCPServices && !slices.Contains(rights.MCPChannelIDs, id) {
		return Channel{}, MCPTool{}, ErrUnavailable
	}
	r, err := s.Wallet.DB.ToolChannel.Query().Where(row.IDEQ(id), row.KindEQ(MCP)).Only(ctx)
	if ent.IsNotFound(err) {
		return Channel{}, MCPTool{}, ErrUnavailable
	}
	if err != nil {
		return Channel{}, MCPTool{}, err
	}
	c, err := decode(r)
	if err != nil {
		return Channel{}, MCPTool{}, err
	}
	for _, t := range c.publishedMCPTools() {
		if c.Enabled && t.Enabled && t.Name == name {
			defaults := s.Settings.Limits()
			c.defaults = &defaults
			err = s.open(&c, r)
			return c, t, err
		}
	}
	return Channel{}, MCPTool{}, ErrUnavailable
}

func (s *Service) StartMCP(ctx context.Context, account string, c Channel, t MCPTool) (*requestlog.ToolCharge, error) {
	price := t.Price
	if price == "" {
		price = c.Price
	}
	return requestlog.New(s.Wallet.DB).WithSettings(s.Settings).StartNamedTool(ctx, s.Wallet, account, MCP, c.ID, c.Name, c.MCPTransport, price, c.Revision, c.Name+" · "+t.Name)
}
