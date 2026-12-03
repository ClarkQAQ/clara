package agent

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"clara/internal/config"
	"clara/internal/db/ent/automationrun"
	"clara/internal/db/ent/sidebargroup"
)

func TestBusinessIDRetries(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			store := openAgentFeatureTestStore(t, backend)
			s := testServiceWithDatabase(t, store, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20})
			t.Run("project", func(t *testing.T) { testProjectTypeIDRetry(t, s) })
			t.Run("automation", func(t *testing.T) { testManualRunTypeIDRetry(t, s) })
		})
	}
}

func testProjectTypeIDRetry(t *testing.T, service *Service) {
	t.Helper()
	ctx := t.Context()
	const account, legacyKey, newKey = "one", "existing-project-request", "new-project-request"
	legacyID := fmt.Sprintf("group_%x", sha256.Sum256([]byte(account+"\x00"+legacyKey)))
	if err := service.DB.SidebarGroup.Create().SetID(legacyID).SetAccountID(account).SetTitle("Legacy project").SetPosition(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	title := "New project"
	stale := int64(-1)
	before, legacy, err := service.PutProject(ctx, account, "", &stale, ProjectPatch{Title: &title, CreateKey: legacyKey})
	if err != nil || len(before.Projects) != 1 || legacy.ID != legacyID || legacy.Title != "Legacy project" {
		t.Fatalf("legacy project retry = %+v, %v", legacy, err)
	}
	patch := ProjectPatch{Title: &title, AutoFolder: true, CreateKey: newKey}
	created, current, err := service.PutProject(ctx, account, "", &before.Version, patch)
	if err != nil || !strings.HasPrefix(current.ID, "group_") || len(current.ID) != len("group_")+26 {
		t.Fatalf("create project = %+v, %v", current, err)
	}
	result, retry, err := service.PutProject(ctx, account, "", &before.Version, patch)
	if err != nil || retry.ID != current.ID || result.Version != created.Version {
		t.Fatalf("new project retry = %+v, %v", retry, err)
	}
	countTest(t, 2, service.DB.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account)))
}

func testManualRunTypeIDRetry(t *testing.T, service *Service) {
	t.Helper()
	ctx := t.Context()
	const account, legacyKey, newKey = "one", "existing-run-request", "new-run-request"
	rule, err := service.PutAutomation(ctx, account, Automation{Kind: AutomationCron, Title: "Test", Prompt: "Do work", Expression: "0 9 * * *"})
	if err != nil {
		t.Fatal(err)
	}
	legacyID := fmt.Sprintf("manual_run_%x", sha256.Sum256([]byte(rule.ID+"\x00"+legacyKey)))
	if err := service.DB.AutomationRun.Create().SetID(legacyID).SetAutomationID(rule.ID).SetAccountID(account).
		SetPrompt(rule.Prompt).SetScheduledAt(now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if retry, err := service.RunAutomationNow(ctx, account, rule.ID, legacyKey); err != nil || retry != legacyID {
		t.Fatalf("legacy run retry = %q, %v", retry, err)
	}
	current, err := service.RunAutomationNow(ctx, account, rule.ID, newKey)
	if err != nil || !strings.HasPrefix(current, "manual_run_") || len(current) != len("manual_run_")+26 {
		t.Fatalf("create manual run = %q, %v", current, err)
	}
	if retry, err := service.RunAutomationNow(ctx, account, rule.ID, newKey); err != nil || retry != current {
		t.Fatalf("new run retry = %q, %v", retry, err)
	}
	countTest(t, 2, service.DB.AutomationRun.Query().Where(automationrun.AutomationIDEQ(rule.ID)))
}
