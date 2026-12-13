package prompt_test

import (
	"slices"
	"strings"
	"testing"

	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func TestInspectSeparatesActiveRulesFromHistoricalInjections(t *testing.T) {
	history := []model.Message{submission("first")}
	rules := windowFragments("old date")
	_, w, err := (prompt.Window{}).Prepare(history, rules)
	if err != nil {
		t.Fatal(err)
	}
	history = append(history, model.Message{Role: model.MessageRoleAssistant}, submission("second"))
	rules[3].Text = "new date"
	rules = slices.Delete(rules, 1, 2)
	_, w, err = w.Prepare(history, rules)
	if err != nil {
		t.Fatal(err)
	}
	active, injections := w.Inspect("base")
	if active[0].Group != "core" || active[0].Before != 1 || active[0].Operation != "" ||
		slices.ContainsFunc(active, func(section prompt.Preview) bool { return section.Kind == "workspace_instructions" }) {
		t.Fatal("active preview retained a removed rule or lost the base")
	}
	if !slices.ContainsFunc(active, func(section prompt.Preview) bool {
		return section.Source == "timestamp" && section.Text == "new date" && section.Group == "environment" && section.Before == 3
	}) {
		t.Fatal("latest environment field is missing its anchor")
	}
	if !slices.ContainsFunc(injections, func(section prompt.Preview) bool {
		return section.Operation == "remove" && section.Source == "/repo/AGENTS.md" && section.Scope == "/repo" &&
			section.Before == 3 && section.Role == "user" && strings.Contains(section.Text, "no longer applies")
	}) {
		t.Fatal("rule withdrawal is missing its source or insertion point")
	}
	if !slices.ContainsFunc(injections, func(section prompt.Preview) bool {
		return section.Operation == "replace" && section.Before == 3 && strings.Contains(section.Text, "<timestamp>new date</timestamp>")
	}) {
		t.Fatal("environment change did not use the rendered field")
	}
}
