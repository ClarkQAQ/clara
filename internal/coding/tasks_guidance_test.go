package coding

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func taskToolOutputs(messages []model.Message) []string {
	var outputs []string
	for _, message := range messages {
		for _, part := range message.Content {
			result, ok := model.AsMessagePart[model.ToolResultPart](part)
			if !ok {
				continue
			}
			if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Output); ok {
				outputs = append(outputs, text.Text)
			} else if failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Output); ok {
				outputs = append(outputs, failure.Error.Error())
			}
		}
	}
	return outputs
}

func TestPlanDelegationAndExecutionFollowup(t *testing.T) {
	for _, role := range []string{"general", "explorer", "reviewer"} {
		t.Run(role, func(t *testing.T) {
			var requests atomic.Int32
			var planningTools []model.Tool
			m := fixtureModel{reply: func(call model.Call) (*model.Response, error) {
				body := contextText(call.Prompt)
				hasShell := slices.ContainsFunc(call.Tools, func(item model.Tool) bool { return item.GetName() == "exec_command" })
				var output string
				if outputs := taskToolOutputs(call.Prompt); len(outputs) > 0 {
					output = outputs[len(outputs)-1]
				}
				switch requests.Add(1) {
				case 1:
					return toolReply("subagent_task", map[string]any{"task_name": "survey", "role": role,
						"message": "Inspect the environment.", "fork_history": role == "general"}, 1), nil
				case 2:
					planningTools = call.Tools
					if len(call.Prompt) == 0 || !strings.Contains(contextText(call.Prompt[:1]), "Current role: "+role) {
						t.Error("child role was not included in the initial developer policy")
					}
					if !hasShell || !strings.Contains(body, "Current mode: plan") || !strings.Contains(body, "Current role: "+role) ||
						!strings.Contains(body, "SSH") || strings.Contains(body, "<proposed_plan>") {
						t.Error("child did not receive the planning role and command policy")
					}
					return toolReply("exec_command", map[string]string{"command": "printf plan-diagnostic"}, 2), nil
				case 3:
					if !strings.Contains(output, "plan-diagnostic") || !strings.Contains(output, "exit_code: 0") {
						t.Errorf("child command failed: %s", output)
					}
					return demoText("Survey complete."), nil
				case 4:
					if !strings.Contains(output, "Survey complete.") {
						t.Errorf("missing child result: %s", output)
					}
					return toolReply("write", map[string]string{"path": "forbidden.txt", "content": "unexpected"}, 4), nil
				case 5:
					if !strings.Contains(output, "unavailable in Plan Mode") {
						t.Errorf("write was not denied: %s", output)
					}
					return demoText("Planning complete."), nil
				case 6:
					if !reflect.DeepEqual(call.Tools, planningTools) || strings.LastIndex(body, "Current mode: execute") <= strings.LastIndex(body, "Current mode: plan") {
						t.Error("execution follow-up changed the tool catalog or missed the mode update")
					}
					if strings.Contains(body, "Shell and mutation tools are unavailable") != (role != "general") {
						t.Error("execution follow-up misstated the role's permissions")
					}
					return toolReply("exec_command", map[string]string{"command": "printf execution-diagnostic"}, 6), nil
				case 7:
					expected := "execution-diagnostic"
					if role != "general" {
						expected = "read-only " + role
					}
					if !strings.Contains(output, expected) {
						t.Errorf("execution follow-up did not restore the role's default permissions: %s", output)
					}
					return demoText("Follow-up complete."), nil
				default:
					return nil, fmt.Errorf("unexpected model request")
				}
			}}
			c, _ := testHost(t, t.TempDir(), m)
			finish(t, c, prompt.Plan, "Delegate an inspection.")
			if _, err := os.Stat(filepath.Join(c.Workspace.Cwd, "forbidden.txt")); !os.IsNotExist(err) {
				t.Fatalf("write reached the filesystem: %v", err)
			}
			if err := c.backend.Send(t.Context(), "survey", "Continue.", true); err != nil {
				t.Fatal(err)
			}
			result, err := c.backend.Wait(t.Context(), "survey", 5*time.Second)
			if err != nil || result.Result != "Follow-up complete." {
				t.Fatalf("follow-up: %+v, %v", result, err)
			}
		})
	}
}

func TestDelegationContractReachesModelAndInvalidNameCanBeCorrected(t *testing.T) {
	var children atomic.Int32
	m := fixtureModel{reply: func(call model.Call) (*model.Response, error) {
		body := contextText(call.Prompt)
		if strings.Contains(body, "<task_assignment>") {
			children.Add(1)
			if !strings.Contains(body, "Current role: explorer") || !strings.Contains(body, "<access>read_only</access>") {
				return nil, fmt.Errorf("child lost role or read-only boundary")
			}
			if !strings.Contains(body, "Shell and mutation tools are unavailable") {
				return nil, fmt.Errorf("read-only child missing Shell policy")
			}
			return demoText("Inspection complete."), nil
		}
		for _, expected := range []string{
			"^[a-z0-9_]{1,100}$", "repo_survey", "fork_history defaults to false", "timeout_ms",
			"explorer and reviewer are read-only", "Inspect list_agents",
			"continue work outside the child's assignment", "when you need the pending result",
		} {
			if !strings.Contains(body, expected) {
				return nil, fmt.Errorf("missing delegation guidance: %s", expected)
			}
		}
		outputs := taskToolOutputs(call.Prompt)
		switch len(outputs) {
		case 0:
			for _, item := range call.Tools {
				if item.GetName() == "spawn_agent" {
					schema := item.(model.FunctionTool).InputSchema
					property := schema["properties"].(map[string]any)["task_name"].(map[string]any)
					if property["pattern"] != "^[a-z0-9_]{1,100}$" {
						return nil, fmt.Errorf("model did not receive task_name schema")
					}
				}
			}
			return toolReply("spawn_agent", map[string]any{"task_name": "repo-survey", "role": "explorer", "message": "Inspect the project."}, 1), nil
		case 1:
			if children.Load() != 0 || !strings.Contains(outputs[0], "task_name") || !strings.Contains(outputs[0], "^[a-z0-9_]{1,100}$") {
				return nil, fmt.Errorf("bad name started a child or returned unclear error: %s", outputs[0])
			}
			return toolReply("subagent_task", map[string]any{"task_name": "repo_survey", "role": "explorer", "message": "Inspect go.mod and report the module name. Do not modify files."}, 2), nil
		case 2:
			if !strings.Contains(outputs[1], "Inspection complete.") || children.Load() != 1 {
				return nil, fmt.Errorf("corrected task failed: %s", outputs[1])
			}
			return demoText("Delegation verified."), nil
		default:
			return nil, fmt.Errorf("unexpected step")
		}
	}}
	c, _ := testHost(t, t.TempDir(), m)
	if got := finish(t, c, prompt.Execute, "Use a read-only subagent to inspect the project.").Response.Content.Text(); got != "Delegation verified." {
		t.Fatal(got)
	}
}

func TestDelegationSchemaReachesBothProtocols(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			c, _ := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
				var payload struct{ Tools []map[string]any }
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				found := 0
				for _, item := range payload.Tools {
					if protocol == "completions" {
						item, _ = item["function"].(map[string]any)
					}
					if item["name"] != "spawn_agent" && item["name"] != "subagent_task" {
						continue
					}
					found++
					parameters, _ := item["parameters"].(map[string]any)
					properties, _ := parameters["properties"].(map[string]any)
					name, _ := properties["task_name"].(map[string]any)
					if name["pattern"] != "^[a-z0-9_]{1,100}$" || !strings.Contains(fmt.Sprint(name["description"]), "repo_survey") {
						t.Error("provider lost task naming contract", name)
					}
				}
				if found != 2 {
					t.Error("delegation tools missing from wire request", found)
				}
				if protocol == "responses" {
					sendResponseText(w)
				} else {
					sendTextSSE(w, "Contract checked.", true)
				}
			})
			c.Host.Config.Protocol = protocol
			factory, err := c.Host.Config.Factory()
			if err != nil {
				t.Fatal(err)
			}
			c.Host.Models = factory
			if err := c.ChangeModel(t.Context(), "fixture", "high"); err != nil {
				t.Fatal(err)
			}
			finish(t, c, prompt.Execute, "Describe the available delegation contract.")
		})
	}
}
