package acptransport

import (
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestMCPServers(t *testing.T) {
	configs, err := MCPServers([]acp.McpServer{
		{Stdio: &acp.McpServerStdio{Name: "local", Command: "helper", Args: []string{"run"}, Env: []acp.EnvVariable{{Name: "KEY", Value: "value"}}}},
		{Http: &acp.McpServerHttpInline{Name: "web", Url: "https://example.test", Headers: []acp.HttpHeader{{Name: "X-Test", Value: "yes"}}}},
	}, "/work")
	if err != nil || len(configs) != 2 {
		t.Fatalf("%+v: %v", configs, err)
	}
	if c := configs[0]; c.Name != "local" || c.Command != "helper" || len(c.Args) != 1 || c.Args[0] != "run" || c.Env["KEY"] != "value" || c.Cwd != "/work" || !c.Required {
		t.Fatalf("stdio: %+v", c)
	}
	if c := configs[1]; c.Name != "web" || c.URL != "https://example.test" || c.Headers["X-Test"] != "yes" || !c.Required {
		t.Fatalf("http: %+v", c)
	}
	if _, err := MCPServers([]acp.McpServer{{Sse: &acp.McpServerSseInline{}}}, ""); err == nil {
		t.Fatal("accepted SSE")
	}
}
