package automation_test

import (
	"errors"
	"testing"

	"clara/ent/cloud/automationrun"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/audit/cloud"
	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/billing/cloud"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/host"
)

func TestPersonalAgentEntitlementLossAndRestoration(t *testing.T) {
	ctx := t.Context()
	s := agenttest.TestAutomationService(t)
	chat, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	cron, err := s.Automation.Put(ctx, "one", automations.Automation{Title: "Check", Prompt: "Check", Expression: "* * * * *", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Automation.UpdateOneID(cron.ID).SetNextAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	inbox, token, err := s.Automation.PutWithCredentials(ctx, "one", automations.Automation{Kind: automations.AutomationInbox, Title: "Inbox", Prompt: "Read", Enabled: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Automation.ReceiveAutomationInbox(ctx, inbox.ID, token, "before", "{}"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Automation.PutWithCredentials(ctx, "one", automations.Automation{Kind: automations.AutomationIMAP, Title: "Mail", Prompt: "Read", Enabled: true, IMAPHost: "mail.example.org", IMAPUsername: "mail"}, "secret"); err != nil {
		t.Fatal(err)
	}
	polls, err := s.Automation.DueAutomationIMAPPolls(ctx, host.Now())
	if err != nil || len(polls) != 1 {
		t.Fatalf("polls before expiration = %v, %v", polls, err)
	}
	if err := s.DB.ResidentAgent.Update().Where(residentagent.AccountIDEQ("one")).SetTickNextAt(1).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.SubmitTest(t, s, chat.ID, "pending", "steer")
	catalog := billing.Service{DB: s.DB}
	settings, err := catalog.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.DefaultTierID = ""
	settings, err = catalog.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Workers.DispatchResident(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.Run.Query().Where(run.KindEQ(run.KindClara), run.StateEQ(run.StateQueued)))
	if _, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "test"}); !errors.Is(err, host.ErrPersonalAgent) {
		t.Fatalf("new personal Agent input: %v", err)
	}
	if _, err := s.Conversations.Send(ctx, "one", chat.ID, "channel", "", "message", "channel"); !errors.Is(err, host.ErrPersonalAgent) {
		t.Fatalf("channel: %v", err)
	}
	if _, err := s.Conversations.Ensure(ctx, "two"); !errors.Is(err, host.ErrPersonalAgent) {
		t.Fatalf("create agent: %v", err)
	}
	if saved, err := s.Conversations.Ensure(ctx, "one"); err != nil || saved.ID != chat.ID {
		t.Fatalf("existing history: %v, %v", saved, err)
	}
	if claim, err := s.Ticks.ClaimAgentTick(ctx, "one", "tick", host.Now()); err != nil || claim != nil {
		t.Fatalf("heartbeat: %v, %v", claim, err)
	}
	if _, err := s.Automation.RunNow(ctx, "one", cron.ID, "manual"); !errors.Is(err, host.ErrPersonalAgent) {
		t.Fatalf("manual run: %v", err)
	}
	if _, err := s.Automation.ReceiveAutomationInbox(ctx, inbox.ID, token, "after", "{}"); !errors.Is(err, host.ErrPersonalAgent) {
		t.Fatalf("HTTP inbox: %v", err)
	}
	if _, err := s.Automation.AddAutomationMessage(ctx, "one", inbox.ID, "after", "", "", "body"); !errors.Is(err, host.ErrPersonalAgent) {
		t.Fatalf("manual inbox: %v", err)
	}
	if current, err := s.Automation.DueAutomationIMAPPolls(ctx, host.Now()); err != nil || len(current) != 0 {
		t.Fatalf("IMAP still polling: %v, %v", current, err)
	}
	if err := s.Automation.CommitAutomationIMAPPoll(ctx, polls[0], 1, 9, 0, []automations.AutomationIMAPMessage{{UID: 9, Body: "test"}}, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Automation.TickAutomations(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.AutomationRun.Query())
	agenttest.CountTest(t, 1, s.DB.AutomationRun.Query().Where(automationrun.DeliveredEQ(false)))
	s.QuotaConcurrentTurns = 1
	ordinary := agenttest.OrdinaryTest(t, s)
	agenttest.SubmitTest(t, s, ordinary.ID, "still available", "steer")
	s.QuotaConcurrentTurns = 0
	settings.DefaultTierID = settings.Tiers[0].ID
	if _, err := catalog.SaveCatalog(ctx, audit.Actor{}, settings.Revision, settings); err != nil {
		t.Fatal(err)
	}
	if err := s.Automation.TickAutomations(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 2, s.DB.AutomationRun.Query().Where(automationrun.DeliveredEQ(true)))
	if saved, err := s.Automation.List(ctx, "one"); err != nil || len(saved) != 3 {
		t.Fatalf("restored rules: %+v, %v", saved, err)
	}
}
