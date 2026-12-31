package conversation_test

import (
	"strings"
	"testing"

	"clara/ent/cloud/automationrun"
	"clara/ent/cloud/sidebargroup"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/chat/cloud/projects"
)

func TestBusinessIDRetries(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			store := agenttest.OpenAgentFeatureTestStore(t, backend)
			s := agenttest.TestServiceWithDatabase(t, store, config.Env{DataRoot: t.TempDir(), BlobBackend: "localfs", MaxFileBytes: 1 << 20})
			t.Run("project", func(t *testing.T) { testProjectTypeIDRetry(t, s) })
			t.Run("automation", func(t *testing.T) { testManualRunTypeIDRetry(t, s) })
		})
	}
}

func testProjectTypeIDRetry(t *testing.T, service *agent.Service) {
	t.Helper()
	ctx := t.Context()
	const account, newKey = "one", "new-project-request"
	title := "New project"
	var version int64
	patch := projects.ProjectPatch{Title: &title, AutoFolder: true, CreateKey: newKey}
	created, current, err := service.Projects.Put(ctx, account, "", &version, patch)
	if err != nil || !strings.HasPrefix(current.ID, "group_") || len(current.ID) != len("group_")+26 {
		t.Fatalf("create project = %+v, %v", current, err)
	}
	result, retry, err := service.Projects.Put(ctx, account, "", &version, patch)
	if err != nil || retry.ID != current.ID || result.Version != created.Version {
		t.Fatalf("new project retry = %+v, %v", retry, err)
	}
	agenttest.CountTest(t, 1, service.DB.SidebarGroup.Query().Where(sidebargroup.AccountIDEQ(account)))
}

func testManualRunTypeIDRetry(t *testing.T, service *agent.Service) {
	t.Helper()
	ctx := t.Context()
	const account, newKey = "one", "new-run-request"
	rule, err := service.Automation.Put(ctx, account, automations.Automation{Kind: automations.AutomationCron, Title: "Test", Prompt: "Do work", Expression: "0 9 * * *"})
	if err != nil {
		t.Fatal(err)
	}
	current, err := service.Automation.RunNow(ctx, account, rule.ID, newKey)
	if err != nil || !strings.HasPrefix(current, "manual_run_") || len(current) != len("manual_run_")+26 {
		t.Fatalf("create manual run = %q, %v", current, err)
	}
	if retry, err := service.Automation.RunNow(ctx, account, rule.ID, newKey); err != nil || retry != current {
		t.Fatalf("new run retry = %q, %v", retry, err)
	}
	agenttest.CountTest(t, 1, service.DB.AutomationRun.Query().Where(automationrun.AutomationIDEQ(rule.ID)))
}
