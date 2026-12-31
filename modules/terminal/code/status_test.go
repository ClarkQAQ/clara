package terminal

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"clara/internal/selected/coding/code"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	"clara/pkg/tui"
)

func TestStatusListsConfigurationResources(t *testing.T) {
	a := testApp(t)
	a.host.Config.Theme = "ocean"
	a.host.Config.Resources = map[string]map[string]string{"themes": {"ocean": "/work/.clara/themes/ocean.json"}}
	a.showStatus()
	text := a.view.history[len(a.view.history)-1].Text
	if !strings.Contains(text, "Theme  ocean") || !strings.Contains(text, "themes/ocean  /work/.clara/themes/ocean.json") {
		t.Fatal(text)
	}
}

func TestExecutionTimersStayInFooter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := testApp(t)
		for _, tc := range []struct {
			mode    string
			tracked bool
			label   string
		}{
			{"", true, "Implementing plan"},
			{core.Persistent, true, "Implementing plan"},
			{core.Persistent, false, "Persistent"},
		} {
			if err := a.conv.Store.SetRuntimeMode(tc.mode); err != nil {
				t.Fatal(err)
			}
			a.run, a.runHasPlan = &core.Run{ID: "active"}, tc.tracked
			a.activity.start()
			a.view.Width = 110
			time.Sleep(65 * time.Second)
			a.onRunEvent(runEvent{event: core.Event{Kind: "model.started"}})
			rows := a.pane().Rows
			if !strings.Contains(rows[0], a.activity.header+" (esc to interrupt)") {
				t.Fatalf("missing activity while waiting for the model: %q", rows)
			}
			line := rows[len(rows)-1]
			if !strings.HasSuffix(line, tc.label+" · 1m 05s") || tui.Width(line) != a.view.Width ||
				strings.Count(strings.Join(rows, "\n"), tc.label) != 1 || strings.ContainsAny(strings.Join(rows, "\n"), "💡∞") {
				t.Fatalf("execution footer: %q", rows)
			}
			for _, width := range []int{1, 7, 16, 23, 40} {
				a.view.Width = width
				line := a.statusLine()
				if tui.Width(line) != width || strings.Contains(line, "∞") || width >= 7 && !strings.HasSuffix(line, "1m 05s") {
					t.Fatalf("width %d: %q", width, line)
				}
			}
			a.run = nil
			if line := a.statusLine(); strings.Contains(line, "1m 05s") || strings.Contains(line, "Implementing plan") {
				t.Fatalf("idle timer: %q", line)
			}
		}
	})
}

type cacheStatusModel struct {
	coding.DemoModel
	gate <-chan struct{}
}

func (m cacheStatusModel) Stream(ctx context.Context, _ model.Call) (model.StreamResponse, error) {
	return func(yield func(model.StreamPart) bool) {
		if m.gate != nil {
			select {
			case <-ctx.Done():
				return
			case <-m.gate:
			}
		}
		yield(model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop, Usage: model.Usage{InputTokens: 20, CacheReadTokens: 80, TotalTokens: 110, CacheReadReported: true}})
	}, nil
}

func TestConfiguredStatusFieldsAndCacheEfficiency(t *testing.T) {
	a := testApp(t)
	a.host.Config.TUI.StatusLine = []string{"round_cache_efficiency", "state", "session_cache_efficiency"}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a.conv.Host.Models = func(context.Context, string) (model.LanguageModel, error) { return cacheStatusModel{}, nil }
	if err := a.conv.ChangeModel(ctx, "demo", ""); err != nil {
		t.Fatal(err)
	}
	run, err := a.conv.Start(ctx, prompt.Execute, "first")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if text := a.status(); text != "Last round cache 80.0% · Ready · Session cache 80.0%" {
		t.Fatal("configured field order or cache ratio", text)
	}
	gate := make(chan struct{})
	a.conv.Host.Models = func(context.Context, string) (model.LanguageModel, error) { return cacheStatusModel{gate: gate}, nil }
	if err := a.conv.ChangeModel(ctx, "demo", ""); err != nil {
		t.Fatal(err)
	}
	a.run, err = a.conv.Start(ctx, prompt.Execute, "second")
	if err != nil {
		t.Fatal(err)
	}
	if text := a.status(); !strings.HasPrefix(text, "Round cache unknown") || !strings.Contains(text, "Session cache 80.0%") {
		t.Fatal("new round must not reuse prior cache rate", text)
	}
	close(gate)
	if _, err := a.run.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if text := a.status(); !strings.HasPrefix(text, "Round cache 80.0% · Working") {
		t.Fatal("active round label", text)
	}
	a.run = nil
	a.host.Config.TUI.StatusLine = []string{}
	if text := a.status(); text != "" {
		t.Fatal("empty field list should hide the left status", text)
	}
}
