package settings_test

import (
	"slices"
	"strings"
	"testing"

	"clara/internal/i18n"
	"clara/internal/selected/agent/cloud/agenttest"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/tool"
)

type preferenceView map[string]struct {
	Version int64          `json:"version"`
	Values  map[string]any `json:"values"`
}

func TestAccountSettingsTools(t *testing.T) {
	s := agenttest.New(t)
	items, _ := s.Tools.Assemble(turnstate.Job{
		Identity: turnstate.Identity{Kind: "ordinary", Account: "one", Conversation: agenttest.OrdinaryTest(t, s).ID},
	})
	get := func(group string) preferenceView {
		t.Helper()
		args := map[string]string{}
		if group != "" {
			args["group"] = group
		}
		return agenttest.ProjectToolValue[preferenceView](t, agenttest.InvokeCatalog(t, items, "clara__settings__config", "read", args))
	}
	patch := func(group string, version int64, changes map[string]any) tool.Result {
		t.Helper()
		return agenttest.InvokeCatalog(t, items, "clara__settings__configure", "write", map[string]any{"group": group, "version": version, "values": changes})
	}
	initial := get("")
	if len(initial) != 6 || initial["sidebar"].Values["show_empty_groups"] != true || initial["composer"].Values["followup_mode"] != "steer" {
		t.Fatal(initial)
	}
	groups := map[string]map[string]any{
		"appearance":  {"mode": "system", "shared": map[string]any{"accent": "#123abc", "contrast": 0}},
		"sidebar":     {"sort": "manual", "show_groups": false},
		"composer":    {"show_swarm_mode": true, "prompt_suggestions": false},
		"locale":      {"locale": i18n.English},
		"timezone":    {"timezone": "America/New_York"},
		"chat_folder": {"folder_id": "root"},
	}
	page := s.DB.WatchPageChanges("one")
	defer page.Close()
	for group, changes := range groups {
		version := initial[group].Version
		result := agenttest.ProjectToolValue[preferenceView](t, patch(group, version, changes))
		if len(result) != 1 || result[group].Version != version+1 {
			t.Fatalf("%s revision: %v", group, result)
		}
		select {
		case <-page.Ready():
			if !slices.Contains(page.Take(), "preferences") {
				t.Fatalf("missing %s notification", group)
			}
		default:
			t.Fatalf("agent did not publish %s", group)
		}
		if stale := patch(group, version, changes); !stale.IsError || !strings.Contains(stale.Content, "another device") {
			t.Fatalf("stale %s accepted: %+v", group, stale)
		}
		select {
		case <-page.Ready():
			t.Fatalf("rejected %s published %v", group, page.Take())
		default:
		}
	}
	current := get("")
	profile := current["appearance"].Values["shared"].(map[string]any)
	if profile["accent"] != "#123abc" || profile["contrast"] != float64(0) || profile["preset"] != "clara" || current["appearance"].Values["mode"] != "system" {
		t.Fatal(current)
	}
	if current["sidebar"].Values["show_pinned"] != true || current["sidebar"].Values["show_groups"] != false || current["composer"].Values["show_swarm_mode"] != true || current["composer"].Values["default_plan_mode"] != false {
		t.Fatal(current)
	}
	if current["timezone"].Values["timezone"] != "America/New_York" || current["locale"].Values["locale"] != i18n.English || current["chat_folder"].Values["path"] != "/" {
		t.Fatal(current)
	}
	for _, change := range []map[string]any{{"shared": map[string]any{"contrast": 101}}, {"bad_key": true}, {"mode": "invalid"}} {
		if result := patch("appearance", current["appearance"].Version, change); !result.IsError {
			t.Fatal(result)
		}
	}
	if get("appearance")["appearance"].Version != current["appearance"].Version {
		t.Fatal("rejected patch advanced version")
	}
}
