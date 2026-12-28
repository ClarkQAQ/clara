package tool

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// MCPName identifies one advertised tool before names are normalized.
// ServerID distinguishes connections which share a display name.
type MCPName struct {
	ServerID, Server, Name string
}

var mcpSeparators = regexp.MustCompile(`[^A-Za-z0-9]+`)

func mcpServerPart(name string) string {
	part := strings.Trim(mcpSeparators.ReplaceAllString(name, "_"), "_")
	// Roam leaves the namespace intact when pi-mcp shortens long identifiers.
	part = strings.TrimSuffix(part[:min(len(part), 30)], "_")
	if part == "" {
		return "server"
	}
	return part
}

func mcpHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func mcpToolName(part, name string, forceHash bool) string {
	var b strings.Builder
	b.WriteString("mcp__" + part + "__")
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
			// JavaScript replaces each UTF-16 code unit.
			if r > 0xffff {
				b.WriteByte('_')
			}
		}
	}
	value := b.String()
	// Pi's provider-compatible identifier is at most 64 ASCII characters.
	if !forceHash && len(value) <= 64 {
		return value
	}
	return value[:min(len(value), 55)] + "_" + mcpHash(part + "\x00" + name)[:8]
}

// MCPNames names an entire catalog in order. A server's first appearance sets
// its priority. The last distinct server sharing a part keeps the plain part.
// If two tools normalize to one identifier, both get stable hash suffixes.
func MCPNames(entries []MCPName) []string {
	names, _ := mcpNames(entries, nil)
	return names
}

func (e MCPName) id() string {
	if e.ServerID != "" {
		return e.ServerID
	}
	return e.Server
}

func mcpNames(entries []MCPName, servers []string) ([]string, map[string]string) {
	parts := make(map[string]string)
	owners := make(map[string]string)
	var ids []string
	addServer := func(e MCPName) {
		id := e.id()
		if _, ok := parts[id]; ok {
			return
		}
		part := mcpServerPart(e.Server)
		ids = append(ids, id)
		owners[part], parts[id] = id, part
	}
	for _, server := range servers {
		addServer(MCPName{Server: server})
	}
	for _, e := range entries {
		addServer(e)
	}
	for _, id := range ids {
		plain := parts[id]
		if owners[plain] == id {
			continue
		}
		digest := mcpHash(id)
		for n := 6; ; n += 2 {
			if n > len(digest) {
				digest += mcpHash(digest)
			}
			part := plain + "_" + digest[:n]
			if _, used := owners[part]; !used {
				parts[id], owners[part] = part, id
				break
			}
		}
	}
	names := make([]string, len(entries))
	counts := make(map[string]int)
	for i, e := range entries {
		names[i] = mcpToolName(parts[e.id()], e.Name, false)
		counts[names[i]]++
	}
	for i, e := range entries {
		if counts[names[i]] <= 1 {
			continue
		}
		part := parts[e.id()]
		candidate := mcpToolName(part, e.Name, true)
		// A server can also advertise the exact name of a suffixed alias.
		for n := 1; counts[candidate] > 0; n++ {
			candidate = mcpToolName(part, fmt.Sprintf("%s\x00%d", e.Name, n), true)
		}
		names[i] = candidate
		counts[candidate] = 1
	}
	return names, parts
}

// MCPTool is the model-visible metadata of one MCP tool.
type MCPTool struct {
	Server       string
	Name         string
	Description  string
	InputSchema  json.RawMessage
	OutputSchema json.RawMessage
	ReadOnly     bool
}

// MCPResultSchema describes a tools/call receipt. The server's own schema
// applies only to structuredContent, including its local JSON pointers.
func MCPResultSchema(raw json.RawMessage) json.RawMessage {
	var schema map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&schema) != nil || schema == nil {
		schema = map[string]any{}
	}
	relocateMCPRefs(schema)
	structured, _ := json.Marshal(schema)
	return json.RawMessage(fmt.Sprintf(`{
		"type":"object","required":["content"],"properties":{
			"content":{"type":"array","items":{"title":"McpContent","type":"object","required":["type"],"properties":{
				"type":{"enum":["text","image","audio","resource_link","resource","tool_use","tool_result"]},
				"text":{"type":"string"},"data":{"type":"string","description":"For images, pass the whole content block to image(block)."},"mimeType":{"type":"string"},
				"uri":{"type":"string"},"name":{"type":"string"},"title":{"type":"string"},"description":{"type":"string"},"size":{"type":"integer"},
				"resource":{"type":"object","required":["uri"],"properties":{
					"uri":{"type":"string"},"mimeType":{"type":"string"},"text":{"type":"string"},"blob":{"type":"string","description":"Base64 bytes."}
				}},
				"id":{"type":"string"},"input":{"type":"object"},"toolUseId":{"type":"string"},
				"content":{"type":"array","items":{"type":"object"}},"structuredContent":{},"isError":{"type":"boolean"}
			}}},
			"structuredContent":%s,"isError":{"type":"boolean","description":"True for a tool error. Check content for details."}
		}
	}`, structured))
}

func relocateMCPRefs(schema any) {
	switch v := schema.(type) {
	case []any:
		for _, sub := range v {
			relocateMCPRefs(sub)
		}
	case map[string]any:
		for key, sub := range v {
			switch key {
			case "$ref":
				if ref, ok := sub.(string); ok && (ref == "#" || strings.HasPrefix(ref, "#/")) {
					v[key] = "#/properties/structuredContent" + ref[1:]
				}
			case "const", "enum", "default", "examples":
				continue
			case "properties", "patternProperties", "dependentSchemas", "dependencies", "$defs", "definitions":
				if fields, ok := sub.(map[string]any); ok {
					for _, field := range fields {
						relocateMCPRefs(field)
					}
				}
			default:
				relocateMCPRefs(sub)
			}
		}
	}
}

// MCPResource is one MCP resource summary.
type MCPResource struct {
	Server      string `json:"server"`
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mime_type,omitempty"`
}

// MCPResourceContent is one resource body.
type MCPResourceContent struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mime_type,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     []byte `json:"blob,omitempty"`
}

// MCPPrompt is one MCP prompt summary.
type MCPPrompt struct {
	Server      string   `json:"server"`
	Name        string   `json:"name"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Arguments   []string `json:"arguments,omitempty"`
}

// MCPCaller is implemented by the MCP connector.
type MCPCaller interface {
	CanonicalTools() []MCPTool
	CallTool(context.Context, string, string, json.RawMessage) (Result, error)
	ListResources(context.Context, string) ([]MCPResource, error)
	ReadResource(context.Context, string, string) (MCPResourceContent, error)
	ListPrompts(context.Context, string) ([]MCPPrompt, error)
	GetPrompt(context.Context, string, string, map[string]string) (string, error)
}

// MCPTools resolves one connection or a whole catalog against the same names.
type MCPTools struct {
	Caller MCPCaller
	Server string
	// Servers includes connections publishing only resources or prompts.
	Servers []string
}

type connectedMCPTool struct {
	Tool
	server string
}

func (t connectedMCPTool) MCPServer() string { return t.server }

// All names the full catalog before selecting a server or filtering by permissions.
func (s *MCPTools) All() []Tool {
	if s == nil || s.Caller == nil {
		return nil
	}
	byServer := make(map[string][]int)
	for _, name := range s.Servers {
		byServer[name] = nil
	}
	if s.Server != "" {
		byServer[s.Server] = nil
	}
	catalog := s.Caller.CanonicalTools()
	entries := make([]MCPName, len(catalog))
	for i, remote := range catalog {
		byServer[remote.Server] = append(byServer[remote.Server], i)
		entries[i] = MCPName{Server: remote.Server, Name: remote.Name}
	}
	servers := slices.Sorted(maps.Keys(byServer))
	names, parts := mcpNames(entries, servers)
	var out []Tool
	for _, server := range servers {
		if s.Server != "" && s.Server != server {
			continue
		}
		part := parts[server]
		used := make(map[string]bool)
		for _, i := range byServer[server] {
			name, remote := names[i], catalog[i]
			used[name] = true
			out = append(out, connectedMCPTool{s.remoteTool(remote, name), server})
		}
		if s.Server != "" || s.Servers != nil {
			// Keep native tool identifiers identical on Code and Cloud. Only the
			// local convenience helper moves when its name is already advertised.
			helper := func(name string) string {
				candidate := mcpToolName(part, name, false)
				for used[candidate] {
					name = "clara_" + name
					candidate = mcpToolName(part, name, false)
				}
				used[candidate] = true
				return candidate
			}
			for _, item := range s.resourceTools(server, helper) {
				out = append(out, connectedMCPTool{item, server})
			}
		}
	}
	return out
}

func (s *MCPTools) Tools() []Tool { return s.All() }

func (s *MCPTools) remoteTool(remote MCPTool, name string) Tool {
	effects := []Effect{EffectOther}
	if remote.ReadOnly {
		effects = []Effect{EffectRead}
	}
	return Func(Definition{
		Name: name, Description: fmt.Sprintf("[%s] %s", remote.Server, remote.Description),
		InputSchema: remote.InputSchema, OutputSchema: MCPResultSchema(remote.OutputSchema), Effects: effects,
	}, func(ctx context.Context, in json.RawMessage) (Result, error) {
		return s.Caller.CallTool(ctx, remote.Server, remote.Name, in)
	})
}

func (s *MCPTools) resourceTools(serverName string, helper func(string) string) []Tool {
	return []Tool{
		Func(Definition{
			Name:         helper("list_resources"),
			Description:  "List tab-separated resource URI, name and MIME type from the " + serverName + " MCP server.",
			OutputSchema: TextSchema(), Effects: []Effect{EffectNetwork, EffectRead}, ParallelSafe: true,
		}, func(ctx context.Context, _ struct{}) (Result, error) {
			resources, err := s.Caller.ListResources(ctx, serverName)
			if err != nil {
				return ErrorResult(err.Error()), nil
			}
			return TextResult(renderResources(resources)), nil
		}),
		Func(Definition{
			Name:         helper("read_resource"),
			Description:  "Read resource text or a binary size summary by URI from the " + serverName + " MCP server.",
			OutputSchema: TextSchema(), Effects: []Effect{EffectNetwork, EffectRead}, ParallelSafe: true,
		}, func(ctx context.Context, in struct {
			URI string `json:"uri" description:"resource URI"`
		}) (Result, error) {
			content, err := s.Caller.ReadResource(ctx, serverName, in.URI)
			if err != nil {
				return ErrorResult(err.Error()), nil
			}
			if content.Text != "" {
				return TextResult(content.Text), nil
			}
			return TextResult(fmt.Sprintf("resource %s contains %d bytes of %s", content.URI, len(content.Blob), content.MIMEType)), nil
		}),
		Func(Definition{
			Name:         helper("list_prompts"),
			Description:  "List tab-separated prompt names and descriptions from the " + serverName + " MCP server.",
			OutputSchema: TextSchema(), Effects: []Effect{EffectNetwork, EffectRead}, ParallelSafe: true,
		}, func(ctx context.Context, _ struct{}) (Result, error) {
			prompts, err := s.Caller.ListPrompts(ctx, serverName)
			if err != nil {
				return ErrorResult(err.Error()), nil
			}
			return TextResult(renderPrompts(prompts)), nil
		}),
		Func(Definition{
			Name:         helper("get_prompt"),
			Description:  "Resolve one prompt template from the " + serverName + " MCP server.",
			OutputSchema: TextSchema(), Effects: []Effect{EffectNetwork, EffectRead}, ParallelSafe: true,
		}, func(ctx context.Context, in struct {
			Name      string            `json:"name" description:"prompt name"`
			Arguments map[string]string `json:"arguments,omitempty" description:"Map of argument names to string values."`
		}) (Result, error) {
			text, err := s.Caller.GetPrompt(ctx, serverName, in.Name, in.Arguments)
			if err != nil {
				return ErrorResult(err.Error()), nil
			}
			return TextResult(text), nil
		}),
	}
}

func renderResources(resources []MCPResource) string {
	if len(resources) == 0 {
		return "No MCP resources."
	}
	var builder strings.Builder
	for _, resource := range resources {
		fmt.Fprintf(&builder, "%s\t%s\t%s\n", resource.URI, resource.Name, resource.MIMEType)
	}
	return strings.TrimSpace(builder.String())
}

func renderPrompts(prompts []MCPPrompt) string {
	if len(prompts) == 0 {
		return "No MCP prompts."
	}
	var builder strings.Builder
	for _, prompt := range prompts {
		fmt.Fprintf(&builder, "%s\t%s\n", prompt.Name, prompt.Description)
	}
	return strings.TrimSpace(builder.String())
}
