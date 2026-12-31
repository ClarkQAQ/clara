package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/tool/subagent"
)

type requestWindow struct {
	Instructions json.RawMessage   `json:"instructions"`
	Input        []json.RawMessage `json:"input"`
	Messages     []json.RawMessage `json:"messages"`
	Tools        json.RawMessage   `json:"tools"`
}

func (f requestWindow) developer(t *testing.T, protocol string) string {
	t.Helper()
	var policy struct {
		Role    string
		Content json.RawMessage
	}
	if err := json.Unmarshal(f.Input[0], &policy); err != nil || policy.Role != "developer" {
		t.Fatal("developer policy missing", err)
	}
	if protocol == "responses" {
		var blocks []struct{ Text string }
		if err := json.Unmarshal(policy.Content, &blocks); err != nil || len(blocks) != 1 {
			t.Fatal("developer policy not consolidated", err)
		}
		return blocks[0].Text
	}
	var text string
	if err := json.Unmarshal(policy.Content, &text); err != nil {
		t.Fatal("developer policy not a single text", err)
	}
	return text
}

const (
	allRequestsMarker = "ALL-REQUESTS-MARKER"
	agentMarker       = "AGENT-ONLY-MARKER"
)

func configureModelPrompts(c *Conversation) {
	profile := c.Host.Config.Models["fixture"]
	profile.AllRequestsPrompt, profile.AgentPrompt = allRequestsMarker, agentMarker
	c.Host.Config.Models["fixture"] = profile
}

func checkModelPrompts(t *testing.T, text string, all, agent int) {
	t.Helper()
	if a, b := strings.Count(text, allRequestsMarker), strings.Count(text, agentMarker); a != all || b != agent {
		t.Errorf("all requests and Agent prompt counts = (%d, %d), want (%d, %d)", a, b, all, agent)
	}
}

func TestModelInstructionsFollowSelection(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			requests := make(chan requestWindow, 3)
			c, _ := remoteProtocolFixture(t, protocol, nil, func(w http.ResponseWriter, r *http.Request) {
				var frame requestWindow
				if err := json.NewDecoder(r.Body).Decode(&frame); err != nil {
					t.Error(err)
				}
				if protocol == "responses" {
					sendResponseText(w)
				} else {
					frame.Input = frame.Messages
					sendTextSSE(w, "Done.", true)
				}
				requests <- frame
			})
			configureModelPrompts(c)
			second := c.Host.Config.Models["second"]
			second.ID = "fixture"
			c.Host.Config.Models["second"] = second
			writeTestFile(t, c.Workspace.Cwd, ".clara/SYSTEM.md", "custom base")
			writeTestFile(t, c.Workspace.Cwd, ".clara/APPEND_SYSTEM.md", "extra base")
			writeTestFile(t, c.Workspace.Cwd, "AGENTS.md", "project instructions")
			for i, name := range []string{"fixture", "second", "fixture"} {
				if err := c.ChangeModel(t.Context(), name, ""); err != nil {
					t.Fatal(err)
				}
				mode := prompt.Execute
				if i == 2 {
					mode = prompt.Plan
				}
				base, count := "custom base\n\nextra base", 0
				if name == "fixture" {
					base, count = allRequestsMarker+"\n\n"+base+"\n\n"+agentMarker, 1
				}
				preview, err := c.InspectContext(t.Context(), mode)
				if err != nil || len(preview.PromptSections) == 0 || preview.PromptSections[0].Text != base {
					t.Fatal("incorrect model prefix in context preview", name, err)
				}
				finish(t, c, mode, "current task")
				frame := <-requests
				checkModelPrompts(t, jsonText(frame.Input), count, count)
				if len(frame.Input) < 3 || !strings.HasPrefix(frame.developer(t, protocol), base+"\n\n<permissions_instructions>") {
					t.Fatal("incorrect developer prefix order", name)
				}
				if !bytes.Contains(frame.Input[1], []byte("project instructions")) || !bytes.Contains(frame.Input[1], []byte(`"role":"user"`)) {
					t.Fatal("project rules missing from user context")
				}
				checkModelPrompts(t, string(c.Session.ContextState())+jsonText(c.Session.Messages()), 0, 0)
			}
			child, err := c.buildTask(t.Context(), subagent.Spec{Role: "reviewer", Model: "second"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, step, err := child.PrepareStep(t.Context(), core.PrepareStepFunctionOptions{})
			if err != nil {
				t.Fatal(err)
			}
			checkModelPrompts(t, jsonText(step.Messages), 0, 0)
		})
	}
}

func TestRequestWindowPrefixSurvivesTurnsRuleChangesAndResume(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		t.Run(protocol, func(t *testing.T) {
			requests := make(chan requestWindow, 8)
			c, _ := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
				var frame requestWindow
				if err := json.NewDecoder(r.Body).Decode(&frame); err != nil {
					t.Error(err)
				}
				if protocol == "completions" {
					frame.Input = frame.Messages
				}
				requests <- frame
				if protocol == "responses" {
					sendResponseText(w)
				} else {
					sendTextSSE(w, "Done.", true)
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
			now := time.Date(2026, 11, 9, 1, 2, 3, 0, time.UTC)
			c.Host.now = func() time.Time { return now }
			writeTestFile(t, c.Workspace.Cwd, "AGENTS.md", "RULE-FULL-CONTENT-alpha")
			var previous, rewindPrefix requestWindow
			for index, input := range []string{"first task", "plan this", "changed rule", "removed rule"} {
				if index == 1 {
					installSkill(t, filepath.Join(c.Workspace.Cwd, ".clara/skills"), "window-test", "Window skill test marker")
				}
				if index == 2 {
					writeTestFile(t, c.Workspace.Cwd, "AGENTS.md", "RULE-FULL-CONTENT-beta")
				}
				if index == 3 {
					if err := c.SetSkillEnabled(t.Context(), filepath.Join(c.Workspace.Cwd, ".clara/skills/window-test"), false); err != nil {
						t.Fatal(err)
					}
					if err := os.Remove(filepath.Join(c.Workspace.Cwd, "AGENTS.md")); err != nil {
						t.Fatal(err)
					}
				}
				now = now.Add(time.Second)
				mode := prompt.Execute
				if index == 1 || index == 2 {
					mode = prompt.Plan
				}
				if err := c.SetPlanMode(mode == prompt.Plan); err != nil {
					t.Fatal(err)
				}
				finish(t, c, mode, input)
				frame := <-requests
				if len(frame.Instructions) != 0 || len(frame.Input) == 0 {
					t.Fatal("expected model input without top-level instructions")
				}
				if index == 0 {
					text := frame.developer(t, protocol)
					if !strings.HasPrefix(text, prompt.Default("base")) || strings.Contains(text, "RULE-FULL-CONTENT") || strings.Contains(text, "<environment_context>") {
						t.Fatal("developer prefix has the wrong base or contains contextual user data")
					}
					for _, section := range []string{"<permissions_instructions>", "<collaboration_mode>", "# Command workflow", "# File edits"} {
						if !strings.Contains(text, section) {
							t.Fatal("merged policy lost section", section)
						}
					}
				}
				if index > 0 && (len(frame.Input) < len(previous.Input) || !reflect.DeepEqual(frame.Input[:len(previous.Input)], previous.Input)) {
					t.Fatalf("request %d changed the old input prefix", index)
				}
				if len(frame.Tools) == 0 || index > 0 && !bytes.Equal(previous.Tools, frame.Tools) {
					t.Fatalf("request %d changed the tool definitions", index)
				}
				delta, _ := json.Marshal(frame.Input[len(previous.Input):])
				if index == 1 {
					rewindPrefix = frame
					if !bytes.Contains(delta, []byte("Window skill test marker")) {
						t.Fatal("new skill catalog missing")
					}
				}
				if index == 3 && !bytes.Contains(delta, []byte("skill catalog")) {
					t.Fatal("disabled catalog not withdrawn")
				}
				if index == 2 {
					if bytes.Contains(delta, []byte("Current mode:")) {
						t.Fatal("unchanged planning instructions repeated")
					}
				} else {
					notice := []byte("Current mode: " + string(mode))
					if bytes.Count(delta, notice) != 1 || bytes.Index(delta, notice) >= bytes.LastIndex(delta, []byte(input)) {
						t.Fatalf("missing mode change before input %q", input)
					}
				}
				body, _ := json.Marshal(frame.Input)
				text := strings.ReplaceAll(strings.ReplaceAll(string(body), `\u003c`, "<"), `\u003e`, ">")
				if strings.Count(text, "environment_context>") != 2 || strings.Contains(text, "timestamp>") || strings.Contains(text, "local_datetime>") || strings.Contains(text, "message_context>") {
					t.Fatal("same-day requests added redundant environment context", text)
				}
				if strings.Contains(text, "context_fragment") || strings.Contains(text, `\"lifecycle\"`) || strings.Count(text, "RULE-FULL-CONTENT-alpha") != 1 {
					t.Fatal("metadata or repeated rules in wire input")
				}
				if index >= 2 && strings.Count(text, "RULE-FULL-CONTENT-beta") != 1 {
					t.Fatal("changed rule missing or repeated")
				}
				if index == 3 && !strings.Contains(text, "no longer applies") {
					t.Fatal("removed rule still appears active")
				}
				if strings.Count(text, "You are Clara Code") != 1 {
					t.Fatal("model input lost or duplicated the base instructions")
				}
				previous = frame
			}
			before := c.Session.ContextState()
			if len(before) == 0 || strings.Contains(string(before), "You are Clara Code") {
				t.Fatal("model window checkpoint is missing or contains the base instructions")
			}
			host, workspace, id := c.Host, c.Workspace, c.Session.ID()
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			store, err := session.Open(host.Config.Home, id, workspace.Root)
			if err != nil {
				t.Fatal(err)
			}
			resumed, err := host.Open(t.Context(), workspace, store, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resumed.Close()
			now = now.Add(time.Second)
			if err := resumed.SetPlanMode(true); err != nil {
				t.Fatal(err)
			}
			finish(t, resumed, prompt.Plan, "after resume")
			frame := <-requests
			if len(frame.Instructions) != 0 || len(frame.Input) < len(previous.Input) || !reflect.DeepEqual(frame.Input[:len(previous.Input)], previous.Input) ||
				!bytes.Equal(frame.Tools, previous.Tools) {
				t.Fatal("resume moved the existing prefix")
			}
			delta, _ := json.Marshal(frame.Input[len(previous.Input):])
			if !bytes.Contains(delta, []byte("Current mode: plan")) {
				t.Fatal("resume lost the mode change")
			}
			for _, test := range []struct {
				at     int
				prefix requestWindow
			}{{-1, frame}, {2, rewindPrefix}} {
				child, err := resumed.Store.Fork(t.Context(), test.at)
				if err != nil {
					t.Fatal(err)
				}
				branch, err := host.Open(t.Context(), workspace, child, nil)
				if err != nil {
					t.Fatal(err)
				}
				window, err := prompt.LoadWindow(branch.Session.ContextState())
				if err != nil || window.Projection != nil || window.CompactedTokens != nil || window.RequestSignature != "" {
					t.Fatalf("fork retained the parent request baseline: %v", err)
				}
				finish(t, branch, prompt.Execute, "continue branch")
				next := <-requests
				if err := branch.Close(); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(next.Tools, test.prefix.Tools) || len(next.Input) < len(test.prefix.Input) || !reflect.DeepEqual(next.Input[:len(test.prefix.Input)], test.prefix.Input) {
					t.Fatalf("fork at %d changed the inherited request", test.at)
				}
				if test.at >= 0 {
					body, _ := json.Marshal(next.Input)
					if bytes.Contains(body, []byte("RULE-FULL-CONTENT-beta")) {
						t.Fatal("rewind inherited a future rule")
					}
				}
			}
			for _, message := range resumed.Session.Messages() {
				if text := session.Text(message); strings.Contains(text, "<environment_context>") || strings.Contains(text, "You are Clara Code") || strings.Contains(text, "<collaboration_mode>") {
					t.Fatal("context entered raw history")
				}
			}
		})
	}
}

func TestSuggestionRequestPrefixAndNextTurn(t *testing.T) {
	for _, protocol := range []string{"responses", "completions"} {
		for _, key := range []string{"", "explicit"} {
			t.Run(protocol+"/"+key, func(t *testing.T) {
				type frame struct {
					requestWindow
					Model      string
					Stream     bool
					ToolChoice string `json:"tool_choice"`
					Key        string `json:"prompt_cache_key"`
					Reasoning  struct{ Effort string }
					Effort     string `json:"reasoning_effort"`
				}
				requests := make(chan frame, 6)
				c, _ := remoteProtocolFixture(t, protocol, nil, func(w http.ResponseWriter, r *http.Request) {
					var f frame
					if err := json.NewDecoder(r.Body).Decode(&f); err != nil {
						t.Error(err)
					}
					if protocol == "completions" {
						f.Input = f.Messages
					} else {
						f.Effort = f.Reasoning.Effort
					}
					requests <- f
					if f.Stream {
						if protocol == "responses" {
							sendResponseTextSSE(w, "First answer.", true)
						} else {
							sendTextSSE(w, "First answer.", true)
						}
						return
					}
					w.Header().Set("Content-Type", "application/json")
					if protocol == "responses" {
						io.WriteString(w, `{"id":"prediction","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Next suggestion."}]}],"usage":{"input_tokens":125,"input_tokens_details":{"cached_tokens":100},"output_tokens":4}}`)
					} else {
						io.WriteString(w, `{"id":"prediction","choices":[{"message":{"role":"assistant","content":"Next suggestion."},"finish_reason":"stop"}],"usage":{"prompt_tokens":125,"prompt_tokens_details":{"cached_tokens":100},"completion_tokens":4,"total_tokens":129}}`)
					}
				})
				start := func(conv *Conversation, text string) *core.Run {
					t.Helper()
					call := conv.Call(prompt.Execute)
					if key != "" {
						call.ProviderOptions.PromptCacheKey = &key
					}
					call.Prompt = text
					conv.startMu.Lock()
					run, err := conv.startRun(t.Context(), call, true)
					conv.startMu.Unlock()
					if err != nil {
						t.Fatal(err)
					}
					if _, err := run.Wait(t.Context()); err != nil {
						t.Fatal(err)
					}
					return run
				}
				if key != "" {
					configureModelPrompts(c)
				}
				if err := c.ChangeModel(t.Context(), "fixture", "high"); err != nil {
					t.Fatal(err)
				}
				c.Host.now = func() time.Time { return time.Date(2026, 11, 9, 1, 2, 3, 0, time.UTC) }
				run := start(c, "First request.")
				before := c.Store.Meta()
				window := c.Session.ContextState()
				done := make(chan string, 1)
				receive := func(_ context.Context, s string) { done <- s }
				if !c.Suggest(run, receive) || c.Suggest(run, receive) {
					t.Fatal("expected one suggestion request")
				}
				select {
				case text := <-done:
					if text != "Next suggestion." {
						t.Fatalf("suggestion %q", text)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("missing suggestion")
				}
				after := c.Store.Meta()
				if after.SuggestionCache.Requests != 1 || after.SuggestionUsage.TotalTokens != 129 || after.SuggestionUsage.CacheReadTokens != 100 || !after.SuggestionUsage.CacheReadReported {
					t.Fatalf("prediction accounting %+v / %+v", after.SuggestionUsage, after.SuggestionCache)
				}
				after.SuggestionCache, after.SuggestionUsage = before.SuggestionCache, before.SuggestionUsage
				if !reflect.DeepEqual(before, after) || !bytes.Equal(window, c.Session.ContextState()) || c.Store.TurnCount() != 1 {
					t.Fatal("suggestion changed session state")
				}
				start(c, "Real follow-up.")
				first, prediction, next := <-requests, <-requests, <-requests
				if key != "" {
					checkModelPrompts(t, jsonText(prediction.Input), 1, 1)
				}
				if len(first.Tools) == 0 || first.Model != "fixture" || first.Effort != "high" || first.Key != key || prediction.ToolChoice != "none" {
					t.Fatalf("model %q, effort %q, cache %q, tool choice %q", first.Model, first.Effort, first.Key, prediction.ToolChoice)
				}
				for _, candidate := range []frame{prediction, next} {
					if candidate.Model != first.Model || candidate.Key != key || candidate.Effort != first.Effort || !bytes.Equal(first.Tools, candidate.Tools) || !bytes.Equal(first.Instructions, candidate.Instructions) {
						t.Fatal("changed model, effort, tools or cache key")
					}
					if len(candidate.Input) != len(first.Input)+2 || !reflect.DeepEqual(candidate.Input[:len(first.Input)], first.Input) {
						t.Fatalf("changed request prefix or extra input (%d -> %d)", len(first.Input), len(candidate.Input))
					}
				}
				last := len(next.Input) - 1
				if !bytes.Equal(prediction.Input[last-1], next.Input[last-1]) || !bytes.Contains(prediction.Input[last-1], []byte("First answer.")) || !bytes.Contains(prediction.Input[last], []byte("Predict")) || !bytes.Contains(next.Input[last], []byte("Real follow-up.")) {
					t.Fatalf("prediction or next turn lost its input boundary: %s / %s", prediction.Input[last-1:], next.Input[last-1:])
				}
				h := c.Host
				h.Config.TUI.PromptSuggestions = new(false)
				store := session.New(h.Config.Home, session.Meta{Project: c.Workspace.Root, Cwd: c.Workspace.Cwd, Model: "fixture"})
				control, err := h.Open(t.Context(), c.Workspace, store, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer control.Close()
				if err := control.ChangeModel(t.Context(), "fixture", "high"); err != nil {
					t.Fatal(err)
				}
				if control.Suggest(start(control, "First request."), receive) {
					t.Fatal("disabled prediction ran")
				}
				start(control, "Real follow-up.")
				if !reflect.DeepEqual(<-requests, first) || !reflect.DeepEqual(<-requests, next) || len(requests) != 0 {
					t.Fatal("main requests differ when suggestions are disabled")
				}
			})
		}
	}
}
