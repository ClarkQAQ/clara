// Package mcp connects Clara Core Agents to MCP servers.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"clara/pkg/model"
	toolapi "clara/pkg/tool"
	"clara/pkg/util/httputil"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// ServerConfig configures one MCP server.
type ServerConfig struct {
	Name      string
	Command   string
	Args      []string
	Env       map[string]string
	Cwd       string
	URL       string
	Headers   map[string]string
	Required  bool
	Timeout   time.Duration
	Transport sdkmcp.Transport

	// ProtocolVersion is the requested handshake version. An empty value
	// uses the SDK default, and the server can negotiate a different version.
	ProtocolVersion string
}

// Status reports one server connection.
type Status struct {
	Name      string
	OK        bool
	Error     string
	ToolCount int
}

// StartupProgress describes the next server connection attempt.
type StartupProgress struct {
	Name      string
	Completed int
	Total     int
}

type binding struct {
	config ServerConfig
	client *sdkmcp.ClientSession

	mu        sync.RWMutex
	tools     []Tool
	resources []Resource
	prompts   []Prompt
}

// Manager owns MCP Client connections.
type Manager struct {
	mu       sync.RWMutex
	bindings map[string]*binding
	status   []Status
	dirty    chan struct{}
	cancel   context.CancelFunc
}

// Connect connects all configured servers. Optional failures are retained in Status.
func Connect(ctx context.Context, configs []ServerConfig) (*Manager, error) {
	return ConnectWithProgress(ctx, configs, nil)
}

// ConnectWithProgress is like Connect and calls report synchronously before each
// server connection attempt. Completed counts previous attempts, including
// optional failures. A nil report disables progress updates.
func ConnectWithProgress(ctx context.Context, configs []ServerConfig, report func(StartupProgress)) (*Manager, error) {
	watchCtx, cancel := context.WithCancel(context.Background())
	manager := &Manager{
		bindings: map[string]*binding{}, dirty: make(chan struct{}, 1), cancel: cancel,
	}
	for i, config := range configs {
		if err := ctx.Err(); err != nil {
			return nil, errors.Join(err, manager.Close())
		}
		if strings.TrimSpace(config.Name) == "" || manager.bindings[config.Name] != nil {
			return nil, errors.Join(errors.New("mcp: server name is empty or duplicated"), manager.Close())
		}
		if report != nil {
			report(StartupProgress{Name: config.Name, Completed: i, Total: len(configs)})
		}
		conn, err := manager.connectOne(ctx, config)
		if err != nil {
			if canceled := ctx.Err(); canceled != nil {
				return nil, errors.Join(canceled, manager.Close())
			}
			manager.status = append(manager.status, Status{Name: config.Name, Error: err.Error()})
			if config.Required {
				manager.Close()
				return nil, fmt.Errorf("mcp: required server %s failed: %w", config.Name, err)
			}
			continue
		}
		manager.mu.Lock()
		manager.bindings[config.Name] = conn
		manager.mu.Unlock()
		manager.status = append(manager.status, Status{Name: config.Name, OK: true, ToolCount: len(conn.tools)})
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, manager.Close())
	}
	go manager.watchRefresh(watchCtx)
	return manager, nil
}

func (m *Manager) connectOne(ctx context.Context, config ServerConfig) (*binding, error) {

	conn := &binding{config: config}
	client := sdkmcp.NewClient(
		&sdkmcp.Implementation{Name: "clara-core", Version: "dev"},
		&sdkmcp.ClientOptions{
			Capabilities: &sdkmcp.ClientCapabilities{},
			ToolListChangedHandler: func(context.Context, *sdkmcp.ToolListChangedRequest) {
				select {
				case m.dirty <- struct{}{}:
				default:
				}
			},
			ResourceListChangedHandler: func(context.Context, *sdkmcp.ResourceListChangedRequest) {
				select {
				case m.dirty <- struct{}{}:
				default:
				}
			},
			PromptListChangedHandler: func(context.Context, *sdkmcp.PromptListChangedRequest) {
				select {
				case m.dirty <- struct{}{}:
				default:
				}
			},
		},
	)
	transport, err := transportFor(ctx, config)
	if err != nil {
		return nil, err
	}
	connectCtx, cancel := config.managementContext(ctx)
	defer cancel()
	session, err := client.Connect(connectCtx, transport, &sdkmcp.ClientSessionOptions{
		ProtocolVersion: config.ProtocolVersion,
	})
	if err != nil {
		return nil, err
	}
	conn.client = session
	if err := refresh(ctx, conn); err != nil {
		session.Close()
		return nil, err
	}
	return conn, nil
}

func transportFor(ctx context.Context, config ServerConfig) (sdkmcp.Transport, error) {
	if config.Transport != nil {
		return config.Transport, nil
	}
	if config.URL != "" && config.Command != "" {
		return nil, errors.New("mcp: server cannot use both command and URL")
	}
	if config.URL != "" {
		httpClient := httputil.Client(0)
		if len(config.Headers) > 0 {
			httpClient = &http.Client{Transport: headerTransport{
				base: httputil.Transport(), headers: config.Headers,
			}}
		}
		return &sdkmcp.StreamableClientTransport{
			Endpoint: config.URL, HTTPClient: httpClient, MaxRetries: 3,
		}, nil
	}
	if config.Command == "" {
		return nil, errors.New("mcp: server needs a command or URL")
	}
	command := exec.CommandContext(context.WithoutCancel(ctx), config.Command, config.Args...)
	command.Dir = config.Cwd
	command.Env = append([]string(nil), os.Environ()...)
	for key, value := range config.Env {
		command.Env = append(command.Env, key+"="+value)
	}
	return &sdkmcp.CommandTransport{Command: command}, nil
}

type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (t headerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	clone.Header = request.Header.Clone()
	for key, value := range t.headers {
		clone.Header.Set(key, value)
	}
	return t.base.RoundTrip(clone)
}

func listTools(ctx context.Context, client *sdkmcp.ClientSession, server string) ([]Tool, error) {
	if init := client.InitializeResult(); init != nil && init.Capabilities != nil && init.Capabilities.Tools == nil && (init.Capabilities.Resources != nil || init.Capabilities.Prompts != nil) {
		return nil, nil
	}
	var toolsList []*sdkmcp.Tool
	for tool, err := range client.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		toolsList = append(toolsList, tool)
	}
	sort.SliceStable(toolsList, func(i, j int) bool { return toolsList[i].Name < toolsList[j].Name })
	remoteTools := make([]Tool, 0, len(toolsList))
	for _, tool := range toolsList {
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			return nil, err
		}
		var output json.RawMessage
		if tool.OutputSchema != nil {
			output, err = json.Marshal(tool.OutputSchema)
			if err != nil {
				return nil, err
			}
		}
		description := strings.TrimSpace(tool.Description)
		if description == "" {
			description = strings.TrimSpace(tool.Title)
		}
		if description == "" {
			description = "The MCP tool " + tool.Name + "."
		}
		readOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint
		remoteTools = append(remoteTools, Tool{
			Server: server, Name: tool.Name, Description: description,
			InputSchema: raw, OutputSchema: output, ReadOnly: readOnly,
		})
	}
	return remoteTools, nil
}

func (c ServerConfig) managementContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if c.Timeout > 0 {
		return context.WithTimeout(ctx, c.Timeout)
	}
	return context.WithCancel(ctx)
}

func refresh(ctx context.Context, conn *binding) error {
	ctx, cancel := conn.config.managementContext(ctx)
	defer cancel()
	remoteTools, err := listTools(ctx, conn.client, conn.config.Name)
	if err != nil {
		return err
	}
	resources, _ := listResources(ctx, conn.client, conn.config.Name)
	prompts, _ := listPrompts(ctx, conn.client, conn.config.Name)
	conn.mu.Lock()
	conn.tools = remoteTools
	conn.resources = resources
	conn.prompts = prompts
	conn.mu.Unlock()
	return nil
}

func (m *Manager) watchRefresh(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.dirty:
			m.mu.RLock()
			bindings := make([]*binding, 0, len(m.bindings))
			for _, conn := range m.bindings {
				bindings = append(bindings, conn)
			}
			m.mu.RUnlock()
			for _, conn := range bindings {
				_ = refresh(ctx, conn)
			}
		}
	}
}

// Tools returns a dynamic tool source for all connected servers.
func (m *Manager) Tools() []toolapi.Tool { return m.ServerTools("") }

// ServerTools selects one connection after resolving the complete catalog.
func (m *Manager) ServerTools(server string) []toolapi.Tool {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	names := make([]string, 0, len(m.bindings))
	for name := range m.bindings {
		names = append(names, name)
	}
	m.mu.RUnlock()
	return (&Tools{Caller: m, Server: server, Servers: names}).All()
}

func (m *Manager) CanonicalTools() []Tool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Tool
	for _, conn := range m.bindings {
		conn.mu.RLock()
		out = append(out, conn.tools...)
		conn.mu.RUnlock()
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Server != out[j].Server {
			return out[i].Server < out[j].Server
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (m *Manager) CallTool(ctx context.Context, server, name string, arguments json.RawMessage) (toolapi.Result, error) {
	conn := m.binding(server)
	if conn == nil {
		return toolapi.ErrorResult("unknown MCP server " + server), errors.New("mcp: server not connected")
	}
	var decoded any
	if len(arguments) > 0 {
		if err := json.Unmarshal(arguments, &decoded); err != nil {
			return toolapi.ErrorResult(err.Error()), nil
		}
	}
	result, err := conn.client.CallTool(ctx, &sdkmcp.CallToolParams{Name: name, Arguments: decoded})
	if err != nil {
		return toolapi.ErrorResult(err.Error()), err
	}
	return toolResult(server+"/"+name, result)
}

func toolResult(name string, result *sdkmcp.CallToolResult) (toolapi.Result, error) {
	if result.NeedsInput() {
		return toolapi.ErrorResult("The MCP service requested additional input and did not complete the call."), nil
	}
	whole := *result
	whole.Meta = nil
	if whole.Content == nil {
		whole.Content = []sdkmcp.Content{}
	}
	raw, err := json.Marshal(&whole)
	if err != nil {
		return toolapi.Result{}, err
	}
	converted, err := modelResult(result)
	if err != nil {
		return toolapi.Result{}, err
	}
	if result.IsError && strings.TrimSpace(converted.Content) == "" {
		converted.Content = "The MCP tool " + name + " failed."
	}
	converted.ScriptValue = json.RawMessage(raw)
	return converted, nil
}

func modelResult(result *sdkmcp.CallToolResult) (toolapi.Result, error) {
	var lines []string
	var images []model.FilePart
	for _, content := range result.Content {
		switch item := content.(type) {
		case *sdkmcp.TextContent:
			lines = append(lines, item.Text)
		case *sdkmcp.ImageContent:
			images = append(images, model.FilePart{Data: item.Data, MediaType: item.MIMEType})
		case *sdkmcp.ResourceLink:
			lines = append(lines, "[resource] "+item.URI)
		case *sdkmcp.EmbeddedResource:
			if item.Resource != nil {
				lines = append(lines, item.Resource.Text)
			}
		default:
			// Keep other blocks without serializing the image payloads beside them.
			raw, err := json.Marshal(item)
			if err != nil {
				return toolapi.Result{}, err
			}
			lines = append(lines, string(raw))
		}
	}
	if result.StructuredContent != nil {
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			return toolapi.Result{}, err
		}
		lines = append(lines, string(raw))
	}
	converted := toolapi.TextResult(strings.Join(lines, "\n"))
	if len(images) != 0 {
		converted = toolapi.MediaResult(converted.Content, images[0].Data, images[0].MediaType)
		converted.AdditionalImages = images[1:]
	}
	converted.IsError = result.IsError
	return converted, nil
}

func (m *Manager) ListResources(ctx context.Context, server string) ([]Resource, error) {
	conn := m.binding(server)
	if conn == nil {
		return nil, errors.New("mcp: server not connected")
	}
	conn.mu.RLock()
	defer conn.mu.RUnlock()
	return append([]Resource(nil), conn.resources...), nil
}

func (m *Manager) ReadResource(ctx context.Context, server, uri string) (ResourceContent, error) {
	conn := m.binding(server)
	if conn == nil {
		return ResourceContent{}, errors.New("mcp: server not connected")
	}
	return readResource(ctx, conn.client, uri)
}

func readResource(ctx context.Context, client *sdkmcp.ClientSession, uri string) (ResourceContent, error) {
	result, err := client.ReadResource(ctx, &sdkmcp.ReadResourceParams{URI: uri})
	if err != nil {
		return ResourceContent{}, err
	}
	if len(result.Contents) == 0 {
		return ResourceContent{}, errors.New("mcp: resource returned no content")
	}
	if len(result.Contents) == 1 {
		first := result.Contents[0]
		return ResourceContent{URI: first.URI, MIMEType: first.MIMEType, Text: first.Text, Blob: first.Blob}, nil
	}
	parts := make([]string, 0, len(result.Contents))
	for _, item := range result.Contents {
		parts = append(parts, resourceText(item))
	}
	return ResourceContent{URI: uri, Text: strings.Join(parts, "\n")}, nil
}

func resourceText(item *sdkmcp.ResourceContents) string {
	if item.Text != "" {
		return item.Text
	}
	return fmt.Sprintf("resource %s contains %d bytes of %s", item.URI, len(item.Blob), item.MIMEType)
}

func (m *Manager) ListPrompts(ctx context.Context, server string) ([]Prompt, error) {
	conn := m.binding(server)
	if conn == nil {
		return nil, errors.New("mcp: server not connected")
	}
	conn.mu.RLock()
	defer conn.mu.RUnlock()
	return append([]Prompt(nil), conn.prompts...), nil
}

func (m *Manager) GetPrompt(ctx context.Context, server, name string, arguments map[string]string) (string, error) {
	conn := m.binding(server)
	if conn == nil {
		return "", errors.New("mcp: server not connected")
	}
	return getPrompt(ctx, conn.client, name, arguments)
}

func getPrompt(ctx context.Context, client *sdkmcp.ClientSession, name string, arguments map[string]string) (string, error) {
	result, err := client.GetPrompt(ctx, &sdkmcp.GetPromptParams{Name: name, Arguments: arguments})
	if err != nil {
		return "", err
	}
	var builder strings.Builder
	for _, prompt := range result.Messages {
		switch content := prompt.Content.(type) {
		case *sdkmcp.TextContent:
			builder.WriteString(content.Text)
		case *sdkmcp.EmbeddedResource:
			if content.Resource != nil {
				builder.WriteString(resourceText(content.Resource))
			}
		case *sdkmcp.ResourceLink:
			builder.WriteString(content.URI)
		case *sdkmcp.ImageContent:
			fmt.Fprintf(&builder, "image: %d bytes of %s", len(content.Data), content.MIMEType)
		case *sdkmcp.AudioContent:
			fmt.Fprintf(&builder, "audio: %d bytes of %s", len(content.Data), content.MIMEType)
		}
		builder.WriteByte('\n')
	}
	return strings.TrimSpace(builder.String()), nil
}

func (m *Manager) binding(server string) *binding {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.bindings[server]
}

// Statuses returns connection health.
func (m *Manager) Statuses() []Status {
	if m == nil {
		return nil
	}
	return append([]Status(nil), m.status...)
}

// Close closes every MCP session.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.mu.Lock()
	bindings := m.bindings
	m.bindings = map[string]*binding{}
	m.mu.Unlock()
	var first error
	for _, conn := range bindings {
		if err := conn.client.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

var _ Caller = (*Manager)(nil)
