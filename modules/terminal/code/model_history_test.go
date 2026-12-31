package terminal

import (
	"strings"
	"testing"

	session "clara/internal/selected/coding/code/store"
	"clara/internal/selected/settings/code"
	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tui"
)

func TestAgentAndPlanEffortPickerDefaultsCurrentAndAtomicSave(t *testing.T) {
	a := testApp(t)
	a.host.Config.Models["demo"] = setting.Model{ID: "demo", Effort: "high", DefaultReasoningLevel: "high", SupportedReasoningLevels: []model.ReasoningEffort{"low", "high"}}
	if err := a.conv.Store.SetSelection("", "demo", "high", "low"); err != nil {
		t.Fatal(err)
	}
	a.picker = &picker{kind: "model", items: []choice{{id: "demo", label: "demo"}}}
	a.handle(tui.Key{Code: "enter"})
	rows := strings.Join(a.pane().Rows, "\n")
	if !strings.Contains(rows, "Agent (1/2)") || !strings.Contains(rows, "High (default) (current)") {
		t.Fatal("missing Agent markers", rows)
	}
	a.picker.selected = 1
	a.handle(tui.Key{Code: "enter"})
	rows = strings.Join(a.pane().Rows, "\n")
	if !strings.Contains(rows, "Plan (2/2)") || !strings.Contains(rows, "Inherit Agent (default)") || !strings.Contains(rows, "Low (current)") {
		t.Fatal("missing Plan markers", rows)
	}
	if a.conv.Store.Meta().Effort != "high" {
		t.Fatal("first stage committed before Plan confirmation")
	}
	a.handle(tui.Key{Code: "escape"})
	if a.picker.items[a.picker.selected].id != "low" {
		t.Fatal("Back lost staged Agent choice")
	}
	a.handle(tui.Key{Code: "enter"})
	a.picker.selected = 0
	a.handle(tui.Key{Code: "enter"})
	if a.picker.kind != "save-model" || a.conv.Store.Meta().Effort != "high" {
		t.Fatal("reasoning committed before selecting a save scope")
	}
	a.handle(tui.Key{Code: "escape"})
	if a.picker.kind != "effort" || a.picker.effortMode != prompt.Plan || a.picker.selected != 0 {
		t.Fatal("lost staged Plan effort")
	}
	a.handle(tui.Key{Code: "enter"})
	a.handle(tui.Key{Code: "enter"})
	meta := a.conv.Store.Meta()
	if a.picker != nil || meta.Effort != "low" || meta.PlanEffort != "" || a.conv.ModeEffort(prompt.Plan) != "low" {
		t.Fatal("Agent/Plan settings not saved together", meta)
	}
}

func TestCommandRecallIsIndependentOfConversationAndPersists(t *testing.T) {
	a := testApp(t)
	a.submit("/pwd")
	a.editor.replace("/sta")
	a.handle(tui.Key{Code: "enter"})
	if a.run != nil || len(a.prompts) != 0 || a.conv.Store.TurnCount() != 0 {
		t.Fatal("local command entered model or rewind history")
	}
	a.handle(tui.Key{Code: "up"})
	if a.editor.text != "/status" {
		t.Fatal("command menu saved partial text", a.editor.text)
	}
	a.handle(tui.Key{Code: "up"})
	if a.editor.text != "/pwd" {
		t.Fatal("command popup stole history navigation", a.editor.text)
	}
	a.handle(tui.Key{Code: "down"})
	if a.editor.text != "/status" {
		t.Fatal(a.editor.text)
	}
	a.handle(tui.Key{Code: "down"})
	if a.editor.text != "" {
		t.Fatal("Down did not restore draft")
	}
	entries, err := session.ReadInputHistory(a.host.Config.Home)
	if err != nil || len(entries) != 2 || entries[1].Text != "/status" {
		t.Fatal("commands not persisted", entries, err)
	}
	a.historyLoaded = false
	a.inputHistory = nil
	a.handle(tui.Key{Code: "up"})
	if a.editor.text != "/status" {
		t.Fatal("history did not reload", a.editor.text)
	}
}

func TestRecalledRichDraftAndClearExclusion(t *testing.T) {
	a := testApp(t)
	terminalSkill(t, a, "alpha", "First skill")
	a.editor.insertSkill("alpha")
	a.editor.insert(" ")
	a.editor.insertImage(session.Attachment{Filename: "fixture.png"})
	a.syncDraftImages()
	a.recordInput(a.editor.text)
	a.editor.replace("")
	a.attachments = nil
	a.recall("up")
	if len(a.editor.skills) != 1 || len(a.editor.images) != 1 || len(a.attachments) != 1 {
		t.Fatal("recall lost rich draft")
	}
	before := len(a.inputHistory)
	a.recordInput("/clear")
	if len(a.inputHistory) != before {
		t.Fatal("clear was added to recall")
	}
}

func TestEffortDefaultMarkerUsesModelMetadata(t *testing.T) {
	a := testApp(t)
	a.host.Config.Models["demo"] = setting.Model{ID: "demo", Effort: "high", DefaultReasoningLevel: "low", SupportedReasoningLevels: []model.ReasoningEffort{"low", "high"}}
	if err := a.conv.Store.SetSelection("", "demo", "high", ""); err != nil {
		t.Fatal(err)
	}
	a.showEfforts(appwire.Selection{Model: "demo"}, prompt.Execute)
	rows := strings.Join(a.pane().Rows, "\n")
	if !strings.Contains(rows, "Low (default)") || !strings.Contains(rows, "High (current)") || strings.Contains(rows, "High (default)") {
		t.Fatal("configured current effort replaced model default marker", rows)
	}
}

func TestPlanFallbackIsIndependentOfAgentUntilReselected(t *testing.T) {
	a := testApp(t)
	if err := a.conv.Store.SetResolvedSelection(appwire.Selection{Model: "demo", Effort: "high", PlanModelDefault: true}); err != nil {
		t.Fatal(err)
	}
	a.showStatus()
	if text := a.view.history[len(a.view.history)-1].Text; !strings.Contains(text, "Agent effort  high") || !strings.Contains(text, "Plan effort  model default") {
		t.Fatal(text)
	}
	a.showEfforts(appwire.Selection{Model: "demo", Effort: "high"}, prompt.Plan)
	rows := strings.Join(a.pane().Rows, "\n")
	if !strings.Contains(rows, "model default (current)") || strings.Count(rows, "(current)") != 1 {
		t.Fatal(rows)
	}
	a.handle(tui.Key{Code: "enter"})
	a.handle(tui.Key{Code: "enter"})
	if a.conv.Store.Meta().PlanModelDefault || a.conv.ModeEffort(prompt.Plan) != "high" {
		t.Fatal("explicit inheritance did not clear Plan fallback")
	}
}

func TestRuntimeAndProviderLevelAreSeparateChoices(t *testing.T) {
	a := testApp(t)
	a.host.Config.Models["demo"] = setting.Model{ID: "demo", SupportedReasoningLevels: []model.ReasoningEffort{"swarm"}}
	for _, tc := range []struct {
		idx     int
		runtime string
	}{{1, ""}, {2, "swarm"}, {3, "persistent"}, {1, ""}} {
		a.showEfforts(appwire.Selection{Model: "demo"}, prompt.Execute)
		a.picker.selected = tc.idx
		a.handle(tui.Key{Code: "enter"})
		if tc.runtime == "" {
			a.handle(tui.Key{Code: "enter"})
		}
		if a.picker.kind != "save-model" {
			t.Fatalf("expected save confirmation for %q", tc.runtime)
		}
		a.handle(tui.Key{Code: "enter"})
		if meta := a.conv.Store.Meta(); meta.Effort != "swarm" || meta.RuntimeMode != tc.runtime {
			t.Fatalf("reasoning level %q, runtime %q", meta.Effort, meta.RuntimeMode)
		}
	}
}
