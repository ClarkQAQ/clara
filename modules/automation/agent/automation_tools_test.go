package automation_test

import (
	"strings"
	"testing"

	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/automation/agent"
	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/pkg/tool"
)

func TestAutomationTools(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	j, _ := agenttest.SupervisorTest(t, s)
	items := s.AutomationTools.Tools(j)
	if len(items) != 7 {
		t.Fatalf("got %d tools", len(items))
	}
	call := func(op string, in any) tool.Result {
		t.Helper()
		return agenttest.InvokeCatalog(t, items, "clara__automation__"+op, op, in)
	}
	rule := agenttest.ProjectToolValue[automations.Automation](t, call("make", map[string]any{"kind": "cron", "expression": "CRON_TZ=Asia/Shanghai 0 9 * * 1-5", "title": "Daily", "prompt": "check changes"}))
	if rule.ID == "" || !rule.Enabled || rule.Next == 0 {
		t.Fatal(rule)
	}
	pause := agenttest.ProjectToolValue[automations.Automation](t, call("configure", map[string]any{"id": rule.ID, "enabled": false}))
	if pause.Enabled || pause.Prompt != rule.Prompt || pause.Expression != rule.Expression {
		t.Fatal(pause)
	}
	id := map[string]string{"id": rule.ID}
	if result := call("configure", map[string]string{"id": rule.ID, "kind": "imap"}); !result.IsError {
		t.Fatal(result)
	}
	if result := call("configure", id); !result.IsError {
		t.Fatal(result)
	}
	list := agenttest.ProjectToolValue[automation.List](t, call("list", map[string]string{"query": "CHANGES"}))
	if len(list.Rules) != 1 || list.Rules[0].ID != rule.ID {
		t.Fatal(list)
	}
	var runID string
	for range 2 {
		run := agenttest.ProjectToolValue[automation.Triggered](t, call("run", id))
		if run.RunID == "" || runID != "" && runID != run.RunID {
			t.Fatal(run)
		}
		runID = run.RunID
	}
	history := agenttest.ProjectToolValue[automation.History](t, call("runs", id))
	if len(history.Runs) != 1 || history.Runs[0].ID != runID || history.Runs[0].State != "pending" {
		t.Fatal(history)
	}
	other := s.AutomationTools.Tools(turnstate.Job{Identity: turnstate.Identity{Account: "two"}})
	if result := agenttest.InvokeCatalog(t, other, "clara__automation__config", "other", id); !result.IsError {
		t.Fatal(result)
	}
	agenttest.ProjectToolValue[automation.Removed](t, call("remove", id))
	if result := call("config", id); !result.IsError {
		t.Fatal(result)
	}
	if pending, err := s.Automation.ReadyAutomationRuns(t.Context(), host.Now()); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
}

func TestAutomationToolsInboxAndIMAP(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	j, _ := agenttest.SupervisorTest(t, s)
	items := s.AutomationTools.Tools(j)
	for _, kind := range []string{"inbox", "imap"} {
		input := map[string]any{"kind": kind, "title": kind, "prompt": "check messages"}
		if kind == "imap" {
			input["imap_host"], input["imap_username"], input["imap_password"] = "mail.example.invalid", "reader", "test-value"
		}
		saved := agenttest.ProjectToolValue[automations.Automation](t, agenttest.InvokeCatalog(t, items, "clara__automation__make", kind, input))
		if saved.Kind != kind || kind == "imap" && (!saved.IMAPHasPassword || saved.IMAPMailbox != "INBOX") {
			t.Fatal(saved)
		}
		in := map[string]string{"id": saved.ID}
		result := agenttest.InvokeCatalog(t, items, "clara__automation__config", kind, in)
		if result.IsError || strings.Contains(result.Content, "test-value") || strings.Contains(result.Content, "token") {
			t.Fatal(result)
		}
		if result := agenttest.InvokeCatalog(t, items, "clara__automation__run", "manual-"+kind, in); !result.IsError {
			t.Fatal(result)
		}
	}
}

func TestAutomationToolsFollowAccountEligibility(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	ctx := t.Context()
	j := turnstate.Job{
		Identity: turnstate.Identity{Kind: "ordinary", Account: "one", Conversation: agenttest.OrdinaryTest(t, s).ID},
	}
	check := func(want int) []tool.Tool {
		t.Helper()
		items, _, err := s.Tools.PrepareTools(ctx, &j)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, item := range items {
			if strings.HasPrefix(item.Info().Name, "clara__automation__") {
				count++
			}
		}
		if count != want {
			t.Fatalf("got %d automation tools, want %d", count, want)
		}
		return items
	}
	items := check(7)
	box := s.AutomationSecrets
	s.AutomationSecrets = nil
	check(0)
	s.AutomationSecrets = box
	wallet := billing.Service{DB: s.DB}
	settings, err := wallet.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.Tiers[0].Rights.PersonalAgent = false
	if _, err := wallet.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	check(0)
	if result := agenttest.InvokeCatalog(t, items, "clara__automation__list", "stale", map[string]string{}); !result.IsError {
		t.Fatal("stale catalog continued to allow automation")
	}
}
