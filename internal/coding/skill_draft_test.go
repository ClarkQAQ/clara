package coding

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
)

func TestSkillDraftPreviewAndConcurrentConfirmation(t *testing.T) {
	ctx := t.Context()
	c, host := testHost(t, t.TempDir(), DemoModel{})
	for _, text := range []string{"First requirement", "Unselected turn", "New requirement"} {
		finish(t, c, prompt.Execute, text)
	}
	turns, err := c.Store.Turns()
	if err != nil || len(turns) != 3 {
		t.Fatalf("turns: %v", err)
	}
	draft, err := c.DraftSkill(ctx, []string{turns[2].ID, turns[0].ID, turns[0].ID})
	if err != nil || len(draft.TurnIDs) != 2 || draft.TurnIDs[0] != turns[0].ID || !strings.Contains(draft.Instructions, "Demo response: New requirement") || strings.Contains(draft.Instructions, "Unselected") {
		t.Fatalf("draft: %+v, %v", draft, err)
	}
	if _, err := c.DraftSkill(ctx, []string{"run_not_here"}); err == nil {
		t.Fatal("accepted source from outside the conversation")
	}
	if _, err := c.ManageSkills(ctx); err != nil {
		t.Fatal(err)
	}
	draft.Name = "repeat-results"
	draft.Description = "Use this workflow: edited.\n---\nKeep the last line."
	draft.Instructions = "Inspect the result.\n\nVerify all requirements."
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.SaveSkillDraft(cancelled, draft); err == nil {
		t.Fatal("cancelled confirmation created a skill")
	}
	for _, dir := range []string{filepath.Join(c.Workspace.Root, ".agents", "skills"), filepath.Join(host.Config.Home, "skills")} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("preview created %s: %v", dir, err)
		}
	}
	var wg sync.WaitGroup
	results := make([]appwire.SavedSkill, 3)
	for index := range results {
		wg.Go(func() {
			saved, err := c.SaveSkillDraft(ctx, draft)
			if err != nil {
				t.Error(err)
			}
			results[index] = saved
		})
	}
	wg.Wait()
	for _, saved := range results {
		if saved != results[0] || saved.Enabled || saved.RequestID != draft.RequestID || saved.Source != filepath.Join(c.Workspace.Root, ".agents", "skills", draft.Name) {
			t.Fatalf("duplicate confirmation: %+v", results)
		}
	}
	saved := results[0]
	if all, err := c.ManageSkills(ctx); err != nil || len(all) != 1 || all[0].Enabled || all[0].Description != draft.Description {
		t.Fatalf("saved: %+v, %v", all, err)
	}
	if enabled, err := c.Skills(ctx); err != nil || len(enabled) != 0 {
		t.Fatal("saving unexpectedly enabled a draft", enabled, err)
	}
	if err := c.SetSavedSkillEnabled(ctx, saved.Source, "other-request", true); err == nil {
		t.Fatal("enabled a replacement draft")
	}
	for range 2 {
		if err := c.SetSavedSkillEnabled(ctx, saved.Source, saved.RequestID, true); err != nil {
			t.Fatal(err)
		}
	}
	draft.Name = "duplicate"
	retry, err := c.SaveSkillDraft(ctx, draft)
	if err != nil || !retry.Enabled || retry.Source != saved.Source {
		t.Fatalf("retry reset or duplicated skill: %+v, %v", retry, err)
	}
	if data, err := os.ReadFile(filepath.Join(saved.Source, "SKILL.md")); err != nil || !strings.Contains(string(data), draft.Instructions) || strings.Contains(string(data), "First requirement") {
		t.Fatalf("edits not preserved: %q, %v", data, err)
	}
	personal, err := c.DraftSkill(ctx, draft.TurnIDs)
	if err != nil {
		t.Fatal(err)
	}
	personal.Scope, personal.Name = "personal", "repeat-results"
	if _, err := c.SaveSkillDraft(ctx, personal); err == nil {
		t.Fatal("replaced a skill with the same name")
	}
	personal.Name = "my-procedure"
	another, err := c.SaveSkillDraft(ctx, personal)
	home, resolveErr := filepath.EvalSymlinks(host.Config.Home)
	if err != nil || resolveErr != nil || another.Source != filepath.Join(home, "skills", personal.Name) {
		t.Fatalf("personal skill: %+v, %v", another, err)
	}
	installSkill(t, filepath.Join(c.Workspace.Root, ".agents", "skills"), personal.Name, "Project override")
	personal.Name = "changed-name"
	recovered, err := c.SaveSkillDraft(ctx, personal)
	if err != nil || recovered != another {
		t.Fatalf("duplicated a shadowed skill: %+v, %v", recovered, err)
	}
}
