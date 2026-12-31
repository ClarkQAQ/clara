package coding

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"clara/internal/selected/settings/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	plantool "clara/pkg/tool/plan"
	"clara/pkg/tool/subagent"
)

func TestCustomDeploymentEffortReachesBothProtocols(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			var expected atomic.Value
			expected.Store("high")
			c, _ := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Model     string `json:"model"`
					Effort    string `json:"reasoning_effort"`
					Reasoning struct {
						Effort  string  `json:"effort"`
						Summary *string `json:"summary"`
					} `json:"reasoning"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				if protocol == "responses" {
					request.Effort = request.Reasoning.Effort
					if request.Reasoning.Summary != nil {
						t.Error("disabled reasoning summary was sent upstream")
						w.WriteHeader(http.StatusUnprocessableEntity)
						return
					}
				}
				if request.Model != "custom-deployment" || request.Effort != expected.Load().(string) {
					t.Errorf("model=%s effort=%q, want %q", request.Model, request.Effort, expected.Load())
				}
				if protocol == "responses" {
					sendResponseText(w)
				} else {
					sendTextSSE(w, "Done.", true)
				}
			})
			c.Host.Config.Protocol = protocol
			c.Host.Config.Models["fixture"] = setting.Model{ID: "custom-deployment", SupportedReasoningLevels: []model.ReasoningEffort{"low", "high"}, DefaultReasoningSummary: "none"}
			c.Host.Config.Models["custom"] = setting.Model{ID: "custom-deployment", SupportedReasoningLevels: []model.ReasoningEffort{"quick", "thorough"}}
			c.Host.Config.Models["plain"] = setting.Model{ID: "custom-deployment", SupportedReasoningLevels: []model.ReasoningEffort{}}
			c.Host.Config.Models["unspecified"] = setting.Model{ID: "custom-deployment"}
			factory, err := c.Host.Config.Factory()
			if err != nil {
				t.Fatal(err)
			}
			c.Host.Models = factory
			if err := c.ChangeModel(t.Context(), "fixture", "high"); err != nil {
				t.Fatal(err)
			}
			finish(t, c, prompt.Execute, "Agent effort")
			if err := c.ChangeSelection(t.Context(), "", "fixture", "low", prompt.Plan); err != nil {
				t.Fatal(err)
			}
			expected.Store("low")
			finish(t, c, prompt.Plan, "Plan effort")
			expected.Store("high")
			finish(t, c, prompt.Execute, "Agent effort still high")
			if err := c.ChangeReasoningSelection(t.Context(), "", "fixture", "low", "low", "swarm"); err != nil {
				t.Fatal(err)
			}
			finish(t, c, prompt.Execute, "Swarm effort")
			if err := c.Store.SetRuntimeMode("persistent"); err != nil {
				t.Fatal(err)
			}
			finish(t, c, prompt.Plan, "Persistent planning effort")
			if err := c.Store.SetRuntimeMode(""); err != nil {
				t.Fatal(err)
			}
			expected.Store("low")
			finish(t, c, prompt.Execute, "Restored effort")
			for _, tc := range []struct{ name, agent, mode, want string }{
				{"custom", "quick", core.Swarm, "thorough"},
				{"custom", "quick", core.Persistent, "thorough"},
				{"plain", "", core.Swarm, ""},
				{"unspecified", "low", core.Persistent, ""},
			} {
				if err := c.ChangeReasoningSelection(t.Context(), "", tc.name, tc.agent, tc.agent, tc.mode); err != nil {
					t.Fatal(err)
				}
				expected.Store(tc.want)
				finish(t, c, prompt.Plan, "Plan with "+tc.name+" in "+tc.mode)
			}
		})
	}
}

func TestSwarmTaskEffortReachesBothProtocols(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			var step atomic.Int32
			want := []string{"high", "low", "medium", "high"}
			c, _ := remoteProtocolFixture(t, protocol, nil, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Effort    string `json:"reasoning_effort"`
					Reasoning struct{ Effort string }
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if protocol == "responses" {
					body.Effort = body.Reasoning.Effort
				}
				n := step.Add(1)
				if int(n) > len(want) || body.Effort != want[n-1] {
					t.Errorf("request %d used %q, expected sequence %v", n, body.Effort, want)
				}
				if n == 1 {
					sendCodeModeCall(w, protocol, `
await tools.clara__subagent__spawn({name:"check",task:"Inspect.",reasoning:"low",wait:true})
await tools.clara__subagent__configure({name:"check",model:null})
return await tools.clara__subagent__send({to:"check",message:"Follow up.",wait:true})`, n)
				} else if protocol == "responses" {
					sendResponseText(w)
				} else {
					sendTextSSE(w, "Done.", true)
				}
			})
			c.Host.Config.Models["fixture"] = setting.Model{ID: "fixture", SupportedReasoningLevels: []model.ReasoningEffort{"low", "medium", "high"}}
			if err := c.ChangeReasoningSelection(t.Context(), "", "fixture", "medium", "low", core.Swarm); err != nil {
				t.Fatal(err)
			}
			finish(t, c, prompt.Execute, "Delegate and follow up.")
			if int(step.Load()) != len(want) {
				t.Fatalf("got %d requests, want %d", step.Load(), len(want))
			}
		})
	}
}

func TestSpecialEffortOnlyAppliesToMainAgent(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	c.Host.Config.Models["fixture"] = setting.Model{ID: "fixture", SupportedReasoningLevels: []model.ReasoningEffort{"low", "xhigh", "high"}}
	c.Host.Config.Models["second"] = setting.Model{ID: "second", SupportedReasoningLevels: []model.ReasoningEffort{"low", "medium", "high"}, Effort: "medium"}
	c.Host.Config.Models["plain"] = setting.Model{ID: "plain", SupportedReasoningLevels: []model.ReasoningEffort{}}
	for _, mode := range []string{core.Swarm, core.Persistent} {
		if err := c.ChangeReasoningSelection(t.Context(), "", "fixture", "low", "high", mode); err != nil {
			t.Fatal(err)
		}
		if level := c.Call(prompt.Plan).ProviderOptions.ReasoningEffort; level == nil || *level != "xhigh" {
			t.Fatalf("%s plan effort %v", mode, level)
		}
		for _, tc := range []struct {
			model, role, reasoning, want string
			plan                         bool
		}{
			{"", "verifier", "", "low", false},
			{"", "general", "", "low", false},
			{"", "general", "", "high", true},
			{"", "explorer", "", "high", false},
			{"", "reviewer", "low", "low", true},
			{"second", "general", "", "medium", false},
			{"second", "general", "low", "low", false},
			{"second", "explorer", "low", "low", false},
			{"plain", "reviewer", "", "", false},
		} {
			ctx := plantool.WithMode(t.Context(), tc.plan)
			setup, err := c.buildTask(ctx, subagent.Spec{Model: tc.model, Role: tc.role, Reasoning: tc.reasoning}, nil)
			if err != nil || setup.Effort != tc.want || setup.RuntimeMode != mode {
				t.Fatalf("%s %+v effort=%q mode=%q: %v", mode, tc, setup.Effort, setup.RuntimeMode, err)
			}
		}
		if _, err := c.buildTask(t.Context(), subagent.Spec{Model: "plain", Role: "reviewer", Reasoning: "low"}, nil); err == nil {
			t.Fatal("unsupported explicit child effort accepted")
		}
	}
}

func TestAgentAndPlanSelectionRejectsPartialChanges(t *testing.T) {
	c, _ := testHost(t, t.TempDir(), DemoModel{})
	c.Host.Config.Models["fixture"] = setting.Model{ID: "fixture", SupportedReasoningLevels: []model.ReasoningEffort{"low", "high"}}
	before := c.Store.Meta()
	if err := c.ChangeReasoningSelection(t.Context(), "", "fixture", "low", "unsupported"); err == nil {
		t.Fatal("unsupported Plan effort accepted")
	}
	after := c.Store.Meta()
	if after.Model != before.Model || after.Effort != before.Effort || after.PlanEffort != before.PlanEffort {
		t.Fatal("invalid settings partially committed")
	}
	if err := c.ChangeReasoningSelection(t.Context(), "", "fixture", "low", "high"); err != nil {
		t.Fatal(err)
	}
	if c.ModeEffort(prompt.Execute) != "low" || c.ModeEffort(prompt.Plan) != "high" {
		t.Fatal("mode efforts not independently saved")
	}
}
