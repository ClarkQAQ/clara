package demo

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/model/provider"
	"clara/pkg/model/relay"
)

func TestResponsesUpstreamViaRelay(t *testing.T) {
	const answer = "Relay demo response."
	upstream := ResponsesUpstream(answer)
	defer upstream.Close()
	handler, err := relay.New(relay.Config{Upstreams: map[string]relay.Upstream{
		"default": {BaseURL: upstream.URL + "/v1", Protocol: relay.ProtocolResponses},
	}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	client, err := provider.New(provider.WithAPI(provider.APIResponses), provider.WithBaseURL(server.URL+"/v1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fixture", "gpt-5.4"} {
		t.Run(name, func(t *testing.T) {
			language, err := client.LanguageModel(t.Context(), name)
			if err != nil {
				t.Fatal(err)
			}
			shell := model.NewAgentTool("shell", "Run a command.", func(context.Context, struct{}, model.ToolCall) (model.ToolResponse, error) {
				t.Error("discovery must not run commands")
				return model.ToolResponse{}, nil
			})
			agent := core.NewAgent(language, core.WithTools(shell))
			result, err := agent.Stream(t.Context(), core.AgentStreamCall{Prompt: "Show the catalog.", StopWhen: []core.StopCondition{core.StepCountIs(3)}})
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Steps) != 2 || result.Response.Content.Text() != answer {
				t.Fatalf("got %d steps and %q", len(result.Steps), result.Response.Content.Text())
			}
			results := result.Steps[0].Content.ToolResults()
			if len(results) != 1 || results[0].ToolName != "codemode" || !strings.Contains(toolOutput(results[0].Result), "shell") {
				t.Fatalf("expected one catalog lookup: %+v", results)
			}
			plain, err := language.Generate(t.Context(), model.Call{
				Prompt: model.Prompt{model.NewUserMessage("Answer directly.")},
				Tools:  []model.Tool{model.FunctionTool{Name: "other", InputSchema: map[string]any{"type": "object"}}},
			})
			if err != nil || plain.Content.Text() != answer || len(plain.Content.ToolCalls()) != 0 {
				t.Fatalf("non-Code Mode response: %+v, %v", plain, err)
			}
		})
	}
}
