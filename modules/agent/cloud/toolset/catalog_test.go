package toolset_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	contexttools "clara/internal/selected/agent/agent/context"
	viewtools "clara/internal/selected/agent/agent/view"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	"clara/internal/selected/agent/cloud/toolset"
	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/chat/cloud/imagelimits"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/media/agent/recognition"
	ticktools "clara/internal/selected/personal-agent/agent"
	"clara/internal/selected/search/agent"
	"clara/pkg/core"
	"clara/pkg/tool/catalog"
	"clara/pkg/tool/run"
	terminaltool "clara/pkg/tool/terminal"
)

func TestCloudToolExposure(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	personal, _ := agenttest.SupervisorTest(t, s)
	chat := agenttest.OrdinaryTest(t, s)
	ordinary := turnstate.Job{Identity: turnstate.Identity{Kind: "ordinary", Account: "one", Conversation: chat.ID}}
	terminal := terminaltool.NewManager(nil, nil)
	defer terminal.Close()
	names := map[string]bool{}
	for _, j := range []turnstate.Job{personal, ordinary} {
		j.Documents, j.ASR = &recognition.DocumentSession{}, &recognition.ASRSession{}
		j.Web = web.AccountSearch{Selected: toolchannel.Channel{FetchEnabled: true}}.Tools()
		items, cwd := s.Tools.Assemble(j)
		vision := &viewtools.Session{Limits: imagelimits.Limits{Supported: true}}
		items = vision.AppendTool(items)
		items = append(items, s.Speech.SpeechTool(j, toolchannel.Channel{}), s.ImageTools.ImageTool(j, cwd))
		items = append(items, terminal.Tools()...)
		items = toolset.AppendRun(j, items, demo.Fixture{}, &contexttools.Editor{}, nil)
		seen := map[string]bool{}
		for _, item := range items {
			n := item.Info().Name
			if seen[n] || catalog.Mode(n) == catalog.Unknown {
				t.Errorf("%s unexpected or duplicate tool %s", j.Kind, n)
			}
			if catalog.Mode(n) == catalog.Script && !strings.HasPrefix(n, core.ScriptNamespace(n)+"__") {
				t.Errorf("wrong namespace for %s", n)
			}
			seen[n], names[n] = true, true
		}
		for _, name := range []string{"clara__question__ask", "clara__question__ask_async"} {
			if seen[name] != (j.Kind == "ordinary") {
				t.Errorf("%s: wrong question exposure: %s", j.Kind, name)
			}
		}
		if !seen["clara__project__make"] {
			t.Errorf("%s: missing project tools", j.Kind)
		}
		for _, n := range []string{"clara__inbox__read", "clara__outbox__list", "clara__message__send"} {
			if seen[n] != (j.Kind == "clara") {
				t.Errorf("%s: wrong exposure: %s", j.Kind, n)
			}
		}
		for _, n := range []string{"clara__verification__report", "clara__tick__report", "clara__runtime__sleep"} {
			if seen[n] {
				t.Errorf("ordinary run received %s", n)
			}
		}
		var actual []string
		for _, info := range core.CodeModeDefinitions(items) {
			actual = append(actual, info.Name)
			names[info.Name] = true
		}
		slices.Sort(actual)
		if !slices.Equal(actual, []string{"codemode", "edit", "handoff", "read", "shell", "view", "write"}) {
			t.Fatal(actual)
		}
	}
	names[ticktools.ReportTickTool(&turnstate.TickOrganizationReport{}, time.Hour).Info().Name] = true
	names[new(run.Runtime).Sleep().Info().Name] = true
	// Verification is private to the independent verifier and covered by TestTurnRuntimeSnapshot.
	names["clara__verification__report"] = true
	if len(names) != 95 {
		t.Errorf("full catalog has %d fixed tools, want 95", len(names))
	}
}
