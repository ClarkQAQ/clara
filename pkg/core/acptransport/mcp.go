package acptransport

import (
	"errors"

	"clara/pkg/tool/mcp"
	acpsdk "github.com/coder/acp-go-sdk"
)

// MCPServers maps session-scoped ACP servers to required MCP connections.
func MCPServers(servers []acpsdk.McpServer, cwd string) ([]mcp.ServerConfig, error) {
	out := make([]mcp.ServerConfig, 0, len(servers))
	for _, item := range servers {
		switch {
		case item.Stdio != nil:
			env := make(map[string]string, len(item.Stdio.Env))
			for _, setting := range item.Stdio.Env {
				env[setting.Name] = setting.Value
			}
			out = append(out, mcp.ServerConfig{Name: item.Stdio.Name, Command: item.Stdio.Command,
				Args: item.Stdio.Args, Env: env, Cwd: cwd, Required: true})
		case item.Http != nil:
			headers := make(map[string]string, len(item.Http.Headers))
			for _, header := range item.Http.Headers {
				headers[header.Name] = header.Value
			}
			out = append(out, mcp.ServerConfig{Name: item.Http.Name, URL: item.Http.Url, Headers: headers, Required: true})
		default:
			return nil, errors.New("ACP MCP server must use stdio or Streamable HTTP")
		}
	}
	return out, nil
}
