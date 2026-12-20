package coding

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	session "clara/internal/store/code"
	"clara/pkg/core/prompt"
)

type requestWindow struct {
	Instructions json.RawMessage   `json:"instructions"`
	Input        []json.RawMessage `json:"input"`
	Messages     []json.RawMessage `json:"messages"`
	Tools        json.RawMessage   `json:"tools"`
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
					installSkill(t, filepath.Join(c.Workspace.Cwd, ".agents/skills"), "window-test", "Window skill test marker")
				}
				if index == 2 {
					writeTestFile(t, c.Workspace.Cwd, "AGENTS.md", "RULE-FULL-CONTENT-beta")
				}
				if index == 3 {
					if err := c.SetSkillEnabled(t.Context(), filepath.Join(c.Workspace.Cwd, ".agents/skills/window-test"), false); err != nil {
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
					var policy struct {
						Role    string
						Content json.RawMessage
					}
					if err := json.Unmarshal(frame.Input[0], &policy); err != nil || policy.Role != "developer" {
						t.Fatal("developer policy missing", err)
					}
					var text string
					if protocol == "responses" {
						var blocks []struct{ Text string }
						if err := json.Unmarshal(policy.Content, &blocks); err != nil || len(blocks) != 1 {
							t.Fatal("developer policy not consolidated", err)
						}
						text = blocks[0].Text
					} else if err := json.Unmarshal(policy.Content, &text); err != nil {
						t.Fatal("developer policy not a single text", err)
					}
					if !strings.HasPrefix(text, prompt.Default("base")) || strings.Contains(text, "RULE-FULL-CONTENT") || strings.Contains(text, "<environment_context>") {
						t.Fatal("developer prefix has the wrong base or contains contextual user data")
					}
					for _, section := range []string{"<permissions_instructions>", "<collaboration_mode>", "# File search", "# Anchored file edits"} {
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
			resumed, err := host.Open(t.Context(), workspace, store, NewQuestions(), nil)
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
				branch, err := host.Open(t.Context(), workspace, child, NewQuestions(), nil)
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
