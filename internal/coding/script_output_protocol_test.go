package coding

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
)

func TestCommandOutputStaysInScriptHistory(t *testing.T) {
	for _, protocol := range []string{"completions", "responses"} {
		t.Run(protocol, func(t *testing.T) {
			var requests atomic.Int32
			c, _ := remoteFixture(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				step := requests.Add(1)
				var payload struct {
					Tools []struct {
						Name     string
						Function struct{ Name string }
					}
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Error(err)
				}
				names := map[string]bool{}
				for _, entry := range payload.Tools {
					names[entry.Name] = true
					names[entry.Function.Name] = true
				}
				if !names["bash"] || names["codemode"] != (step < 3) || names["list"] || names["grep"] || names["clara__terminal__open"] {
					t.Errorf("request %d declared %v", step, names)
				}
				if step == 1 {
					sendCodeModeCall(w, protocol, `const r=await tools.bash({command:"printf '%s%s' private- transcript"}); return {exitCode:r.exitCode}`, step)
					return
				}
				text := string(body)
				if strings.Contains(text, "private-transcript") || strings.Contains(text, "bash_output") || !strings.Contains(text, `exitCode\":0`) {
					t.Errorf("expected only the script return value in request %d: %s", step, body[max(0, len(body)-350):])
				}
				if protocol == "responses" {
					sendResponseTextSSE(w, "Done", true)
				} else {
					sendTextSSE(w, "Done", true)
				}
			})
			if protocol == "responses" {
				c.Host.Config.Protocol = protocol
				factory, err := c.Host.Config.Factory()
				if err != nil {
					t.Fatal(err)
				}
				c.Host.Models = factory
				if err := c.ChangeModel(t.Context(), "fixture", ""); err != nil {
					t.Fatal(err)
				}
			}
			finish(t, c, prompt.Execute, "Inspect command")
			if _, err := c.ToolGroups(t.Context(), &appwire.ToolGroupChange{Scope: "session", Name: "codemode", Enabled: new(false)}); err != nil {
				t.Fatal(err)
			}
			finish(t, c, prompt.Execute, "Read the result without running a script")
			if requests.Load() != 3 {
				t.Fatalf("unexpected requests %d", requests.Load())
			}
		})
	}
}
