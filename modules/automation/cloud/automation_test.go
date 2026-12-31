package automation_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/automation"
	"clara/ent/cloud/automationmessage"
	"clara/ent/cloud/automationrun"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
	"clara/ent/cloud/run"
	"clara/internal/secret"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/util/id"
)

func automationEventKey(t *testing.T, service *agent.Service, kind, runID string) string {
	t.Helper()
	clara, err := service.Conversations.Ensure(t.Context(), "one")
	if err != nil {
		t.Fatal(err)
	}
	return id.Derive("event", "resident", clara.ID+":"+kind+":"+runID)
}

func TestAutomationInboxPaginationAndClaraDispatch(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	ctx := t.Context()
	rule, token, err := s.Automation.PutWithCredentials(ctx, "one", automations.Automation{
		Kind: automations.AutomationInbox, Title: "\u6536\u4ef6\u7bb1", Prompt: "\u6c47\u603b\u4e8b\u4ef6", Enabled: true,
	}, "")
	if err != nil || token == "" {
		t.Fatalf("create inbox: %v, token set=%v", err, token != "")
	}
	const payloadFormat = "{\"from\":\"API\",\"subject\":\"\u901a\u77e5 %d\",\"body\":\"\u6b63\u6587\",\"marker\":\"{{.Task}}\",\"number\":1e900}" + "\n "
	var firstID string
	for number := range automations.AutomationMessagePageSize + 2 {
		body := fmt.Sprintf(payloadFormat, number)
		messageID, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, fmt.Sprint(number), body)
		if err != nil {
			t.Fatal(err)
		}
		if number == 0 {
			firstID = messageID
		}
	}
	rule.Enabled = false
	if _, err := s.Automation.Put(ctx, "one", rule); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, "new", `null`); !errors.Is(err, automations.ErrAutomationPaused) {
		t.Fatalf("paused inbox accepted new message: %v", err)
	}
	if retry, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, "0", fmt.Sprintf(payloadFormat, 0)); err != nil || retry != firstID {
		t.Fatalf("paused inbox retry returned %q and %v", retry, err)
	}
	if _, err := s.Automation.ListAutomationMessages(ctx, "two", rule.ID, 0); !ent.IsNotFound(err) {
		t.Fatalf("cross-account history: %v", err)
	}
	page, err := s.Automation.ListAutomationMessages(ctx, "one", rule.ID, 0)
	if err != nil || len(page) != automations.AutomationMessagePageSize+1 || page[0].Delivered || page[0].From != "API" || page[0].Subject != "\u901a\u77e5 21" {
		t.Fatalf("first page of length %d: %v", len(page), err)
	}
	if err := s.Automation.TickAutomations(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Automation.TickAutomations(ctx); err != nil {
		t.Fatal(err)
	}
	older, err := s.Automation.ListAutomationMessages(ctx, "one", rule.ID, page[automations.AutomationMessagePageSize-1].Cursor)
	if err != nil || len(older) != 2 || older[1].ID != firstID || !older[1].Delivered || older[1].ReadByClara || older[1].Body != "\u6b63\u6587" {
		t.Fatalf("older page: %+v, %v", older, err)
	}
	eventBody, err := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("inbox"), residentevent.KeyEQ(automationEventKey(t, s, "inbox", firstID)),
		residentevent.HasAgentWith(residentagent.AccountIDEQ("one"))).Select(residentevent.FieldBody).String(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if eventBody != firstID {
		t.Fatalf("unexpected Clara input: %q", eventBody)
	}
	agenttest.CountTest(t, automations.AutomationMessagePageSize+2, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("inbox")))

	clara, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	j := agenttest.NextJob(t, s, clara.ID)
	state, err := s.Execution.Begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin Clara run: %v", err)
	}
	if _, err := s.Execution.Receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	older, err = s.Automation.ListAutomationMessages(ctx, "one", rule.ID, page[automations.AutomationMessagePageSize-1].Cursor)
	if err != nil || len(older) != 2 || older[1].ID != firstID || older[1].ReadByClara {
		t.Fatalf("notification changed read status: %+v, %v", older, err)
	}
	for range 2 {
		result := agenttest.ReadTestInboxMessage(t, s, "one", firstID)
		if result.Task != rule.Prompt || result.Source != "http" || string(result.Message) != strings.TrimSpace(fmt.Sprintf(payloadFormat, 0)) {
			t.Fatalf("unexpected inbox result: %+v", result)
		}
	}
	older, err = s.Automation.ListAutomationMessages(ctx, "one", rule.ID, page[automations.AutomationMessagePageSize-1].Cursor)
	if err != nil || len(older) != 2 || older[1].ID != firstID || !older[1].ReadByClara || older[0].ReadByClara {
		t.Fatalf("Clara receipt after tool read: %+v, %v", older, err)
	}

	if _, _, err := s.Automation.Runs(ctx, "two", rule.ID, ""); !ent.IsNotFound(err) {
		t.Fatalf("cross-account run history: %v", err)
	}
	first, before, err := s.Automation.Runs(ctx, "one", rule.ID, "")
	if err != nil || len(first) != automations.AutomationMessagePageSize || before != first[len(first)-1].ID {
		t.Fatalf("first run history page: %v, cursor %q, %v", first, before, err)
	}
	last, next, err := s.Automation.Runs(ctx, "one", rule.ID, before)
	if err != nil || next != "" || len(last) != 2 {
		t.Fatalf("second run history page: %v, cursor %q, %v", last, next, err)
	}
	watch := s.DB.WatchPageChanges("one")
	defer watch.Close()
	if err := s.DB.Run.UpdateOneID(j.Turn).SetState(run.StateCompleted).SetFinishedAt(12345).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(watch.Take(), "automation-runs") {
		t.Fatal("automation history missed the end of its assigned run")
	}
	records, _, err := s.Automation.Runs(ctx, "one", rule.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	tail, _, err := s.Automation.Runs(ctx, "one", rule.ID, before)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range append(records, tail...) {
		if entry.ID == firstID {
			found = true
			if entry.State != "completed" || entry.FinishedAt != 12345 {
				t.Fatalf("completed occurrence: %+v", entry)
			}
		}
	}
	if !found {
		t.Fatal("missing completed occurrence")
	}

	ordinary := agenttest.OrdinaryTest(t, s)
	if _, err := s.Conversations.Send(ctx, "one", ordinary.ID, "run automation", "", "no-ordinary", "automation"); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("ordinary agent accepted automation: %v", err)
	}
}

func TestAutomationIMAPPollPreservesCursorOnPasswordChange(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	ctx := t.Context()
	rule, _, err := s.Automation.PutWithCredentials(ctx, "one", automations.Automation{
		Kind: automations.AutomationIMAP, Title: "\u90ae\u4ef6", Prompt: "\u5f52\u6863\u90ae\u4ef6", Enabled: true,
		IMAPHost: "mail.example.org", IMAPUsername: "me@example.org",
	}, "original password")
	if err != nil || !rule.IMAPHasPassword || rule.IMAPPort != 993 || rule.IMAPMailbox != "INBOX" {
		t.Fatalf("create IMAP: %+v %v", rule, err)
	}
	polls, err := s.Automation.DueAutomationIMAPPolls(ctx, host.Now())
	if err != nil || len(polls) != 1 {
		t.Fatalf("initial poll: %v, count %d", err, len(polls))
	}
	if err := s.Automation.CommitAutomationIMAPPoll(ctx, polls[0], 1, 7, 0, nil, ""); err != nil {
		t.Fatal(err)
	}
	polls, err = s.Automation.DueAutomationIMAPPolls(ctx, host.Now())
	if err != nil || len(polls) != 1 || polls[0].IMAPLastUID != 7 {
		t.Fatalf("poll with baseline: %v, count %d", err, len(polls))
	}
	old := polls[0]
	if _, _, err := s.Automation.PutWithCredentials(ctx, "one", rule, "rotated password"); err != nil {
		t.Fatal(err)
	}
	mail := automations.AutomationIMAPMessage{UID: 8, From: "me@example.org", Subject: "\u66f4\u65b0", Body: "\u90ae\u4ef6\u6b63\u6587", BodyStatus: "truncated"}
	if err := s.Automation.CommitAutomationIMAPPoll(ctx, old, 1, 8, 0, []automations.AutomationIMAPMessage{mail}, ""); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 0, s.DB.AutomationMessage.Query())
	polls, err = s.Automation.DueAutomationIMAPPolls(ctx, host.Now())
	if err != nil || len(polls) != 1 || polls[0].IMAPLastUID != 7 || polls[0].TriggerRevision == old.TriggerRevision {
		t.Fatalf("poll after password change: %v, count %d", err, len(polls))
	}
	if err := s.Automation.CommitAutomationIMAPPoll(ctx, polls[0], 1, 8, 0, []automations.AutomationIMAPMessage{mail}, ""); err != nil {
		t.Fatal(err)
	}
	stored, err := s.Automation.ListAutomationMessages(ctx, "one", rule.ID, 0)
	if err != nil || len(stored) != 1 || stored[0].BodyStatus != "truncated" || stored[0].Body != mail.Body {
		t.Fatalf("stored message: %+v, %v", stored, err)
	}
	if canceled, err := s.Automation.DeleteAutomationMessage(ctx, "one", rule.ID, stored[0].ID); err != nil || !canceled {
		t.Fatalf("delete pending IMAP message: %v %v", canceled, err)
	}
	if err := s.DB.Automation.UpdateOneID(rule.ID).SetImapLastUID(7).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	polls, err = s.Automation.DueAutomationIMAPPolls(ctx, host.Now())
	if err != nil || len(polls) != 1 {
		t.Fatalf("poll with repeated UID: %v, count %d", err, len(polls))
	}
	next := mail
	next.UID = 9
	if err := s.Automation.CommitAutomationIMAPPoll(ctx, polls[0], 1, 9, 0, []automations.AutomationIMAPMessage{mail, next}, ""); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.Automation.ListAutomationMessages(ctx, "one", rule.ID, 0); err != nil || len(rows) != 1 || rows[0].ID == stored[0].ID {
		t.Fatalf("repeated IMAP UID restored deleted message: %+v %v", rows, err)
	}
	rule.IMAPHost = "other.example.org"
	if _, err := s.Automation.Put(ctx, "one", rule); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("credential reused for different server: %v", err)
	}
	if _, _, err := s.Automation.PutWithCredentials(ctx, "one", rule, "other password"); err != nil {
		t.Fatal(err)
	}
	polls, err = s.Automation.DueAutomationIMAPPolls(ctx, host.Now())
	if err != nil || len(polls) != 1 || polls[0].IMAPLastUID != 0 || polls[0].IMAPUIDValidity != 0 {
		t.Fatalf("poll after endpoint change: %v, count %d", err, len(polls))
	}
	if err := s.DB.Account.UpdateOneID("one").SetDisabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Automation.CommitAutomationIMAPPoll(ctx, polls[0], 1, 8, 0, []automations.AutomationIMAPMessage{mail}, ""); err != nil {
		t.Fatal(err)
	}
	if disabled, err := s.Automation.DueAutomationIMAPPolls(ctx, host.Now()); err != nil || len(disabled) != 0 {
		t.Fatalf("disabled account polling: %v, count %d", err, len(disabled))
	}
	if err := s.Automation.DeliverAutomationRuns(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 2, s.DB.AutomationMessage.Query())
	agenttest.CountTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("inbox")))
	agenttest.CountTest(t, 1, s.DB.AutomationRun.Query().Where(automationrun.NextAttemptAtGT(time.Now().UnixMilli())))
}

func TestAutomationInboxReadAndDeletePreserveReceipt(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	ctx := t.Context()
	rule, token, err := s.Automation.PutWithCredentials(ctx, "one", automations.Automation{
		Kind: automations.AutomationInbox, Title: "\u6536\u4ef6\u7bb1", Prompt: "\u6c47\u603b\u4e8b\u4ef6", Enabled: true,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	const raw = "{\"topic\":\"\u6784\u5efa\",\"from\":\"CI\",\"subject\":\"\u56de\u5f52\",\"body\":\"\u91cd\u8dd1\u9a8c\u8bc1\"}"
	beforeDelivery, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, "before-delivery", raw)
	if err != nil {
		t.Fatal(err)
	}
	messages, err := s.Automation.ListAutomationMessages(ctx, "one", rule.ID, 0)
	if err != nil || len(messages) != 1 || messages[0].ReadByClara || messages[0].Delivered ||
		messages[0].Topic != "\u6784\u5efa" || messages[0].From != "CI" {
		t.Fatalf("unexpected inbox state before delivery: %+v, %v", messages, err)
	}
	selected, err := s.Automation.ReadyAutomationRuns(ctx, host.Now())
	if err != nil || len(selected) != 1 || selected[0].ID != beforeDelivery {
		t.Fatalf("expected dispatcher candidate: %+v, %v", selected, err)
	}
	if _, err := s.Automation.DeleteAutomationMessage(ctx, "two", rule.ID, beforeDelivery); !ent.IsNotFound(err) {
		t.Fatalf("cross-account deletion: %v", err)
	}
	for range 2 {
		if canceled, err := s.Automation.DeleteAutomationMessage(ctx, "one", rule.ID, beforeDelivery); err != nil || !canceled {
			t.Fatalf("delete pending message: %v %v", canceled, err)
		}
	}
	if err := s.Automation.DeliverAutomationRun(ctx, selected[0].AccountID, selected[0].ID); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.Automation.ReadyAutomationRuns(ctx, host.Now()); err != nil || len(rows) != 0 {
		t.Fatalf("canceled candidates: %+v, %v", rows, err)
	}
	agenttest.CountTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("inbox")))
	afterDelivery, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, "after-delivery", raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Automation.DeliverAutomationRuns(ctx); err != nil {
		t.Fatal(err)
	}
	messages, err = s.Automation.ListAutomationMessages(ctx, "one", rule.ID, 0)
	if err != nil || len(messages) != 1 || messages[0].ReadByClara || messages[0].ID != afterDelivery || !messages[0].Delivered {
		t.Fatalf("delivery incorrectly changed read state: %+v, %v", messages, err)
	}
	for range 2 {
		if canceled, err := s.Automation.DeleteAutomationMessage(ctx, "one", rule.ID, afterDelivery); err != nil || canceled {
			t.Fatalf("delete delivered message: %v %v", canceled, err)
		}
	}
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("inbox"),
		residentevent.KeyEQ(automationEventKey(t, s, "inbox", afterDelivery)), residentevent.BodyEQ(afterDelivery)))
	agenttest.RequireInboxUnavailable(t, s, "one", afterDelivery)
	assertDeletedAutomationMessages(t, 2, s.DB.AutomationMessage.Query().Where(automationmessage.BodyStatusEQ("")))
	if rows, err := s.Automation.ListAutomationMessages(ctx, "one", rule.ID, 0); err != nil || len(rows) != 0 {
		t.Fatalf("deleted messages still listed: %+v %v", rows, err)
	}
	rule.Enabled = false
	if _, err := s.Automation.Put(ctx, "one", rule); err != nil {
		t.Fatal(err)
	}
	for key, originalID := range map[string]string{"before-delivery": beforeDelivery, "after-delivery": afterDelivery} {
		if replay, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, key, raw); err != nil || replay != originalID {
			t.Fatalf("replay after deletion: %q %v", replay, err)
		}
		if _, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, key, raw+" "); !errors.Is(err, automations.ErrAutomationInboxConflict) {
			t.Fatalf("replay changed raw data: %v", err)
		}
	}
}

func TestAutomationInboxDeleteCompetesWithDispatch(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	ctx := t.Context()
	rule, token, err := s.Automation.PutWithCredentials(ctx, "one", automations.Automation{
		Kind: automations.AutomationInbox, Title: "\u7ade\u4e89\u6d4b\u8bd5", Prompt: "\u6c47\u603b\u4e8b\u4ef6", Enabled: true,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Ensure(ctx, "one"); err != nil {
		t.Fatal(err)
	}

	const entries = 8
	const raw = "{\"topic\":\"\u6784\u5efa\",\"from\":\"CI\",\"subject\":\"\u56de\u5f52\",\"body\":\"\u91cd\u8dd1\u9a8c\u8bc1\"}"
	for index := range entries {
		key := fmt.Sprintf("race-%d", index)
		messageID, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, key, raw)
		if err != nil {
			t.Fatal(err)
		}
		ready := make(chan struct{}, 2)
		start := make(chan struct{})
		var competitors sync.WaitGroup
		var canceled bool
		var deleteErr, dispatchErr error
		competitors.Go(func() {
			ready <- struct{}{}
			<-start
			canceled, deleteErr = s.Automation.DeleteAutomationMessage(ctx, "one", rule.ID, messageID)
		})
		competitors.Go(func() {
			ready <- struct{}{}
			<-start
			dispatchErr = s.Automation.DeliverAutomationRun(ctx, "one", messageID)
		})
		<-ready
		<-ready
		close(start)
		competitors.Wait()
		if deleteErr != nil || dispatchErr != nil {
			t.Fatalf("entry %d: deletion error %v, dispatch error %v", index, deleteErr, dispatchErr)
		}
		eventID := automationEventKey(t, s, "inbox", messageID)
		hasEvent, err := s.DB.ResidentEvent.Query().Where(residentevent.KeyEQ(eventID)).Exist(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if canceled == hasEvent {
			t.Fatalf("entry %d: deletion canceled=%v, Clara event exists=%v", index, canceled, hasEvent)
		}
		if replay, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, key, raw); err != nil || replay != messageID {
			t.Fatalf("entry %d replay: %q %v", index, replay, err)
		}
	}
	if messages, err := s.Automation.ListAutomationMessages(ctx, "one", rule.ID, 0); err != nil || len(messages) != 0 {
		t.Fatalf("deleted entries in inbox: %+v %v", messages, err)
	}
	if pending, err := s.Automation.ReadyAutomationRuns(ctx, host.Now()); err != nil || len(pending) != 0 {
		t.Fatalf("deleted entries still dispatchable: %+v %v", pending, err)
	}
	assertDeletedAutomationMessages(t, entries, s.DB.AutomationMessage.Query().Where(automationmessage.AutomationIDEQ(rule.ID)))
}

func TestAutomationInboxCredentialReadResetAndLegacyAuthentication(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	ctx := t.Context()
	draft := automations.Automation{Kind: automations.AutomationInbox, Title: "\u6536\u4ef6\u7bb1", Prompt: "\u5904\u7406\u4e8b\u4ef6", Enabled: true}
	rule, token, err := s.Automation.PutWithCredentials(ctx, "one", draft, "")
	if err != nil || token == "" {
		t.Fatalf("create inbox: token returned=%v, error=%v", token != "", err)
	}
	credential, err := s.DB.Automation.Get(ctx, rule.ID)
	if err != nil {
		t.Fatal(err)
	}
	digest, cipher := credential.InboxTokenHash, credential.InboxTokenCiphertext
	if len(digest) != 32 || len(cipher) == 0 || bytes.Contains(cipher, []byte(token)) {
		t.Fatal("expected a digest and an encrypted token without the original value")
	}
	if current, err := s.Automation.GetAutomationInboxToken(ctx, "one", rule.ID); err != nil || current != token {
		t.Fatalf("read inbox token: same=%v, error=%v", current == token, err)
	}
	if _, err := s.Automation.GetAutomationInboxToken(ctx, "two", rule.ID); !ent.IsNotFound(err) {
		t.Fatalf("cross-account token read: %v", err)
	}
	if _, err := s.Automation.RotateAutomationInboxToken(ctx, "two", rule.ID); !ent.IsNotFound(err) {
		t.Fatalf("cross-account token reset: %v", err)
	}
	cron, err := s.Automation.Put(ctx, "one", automations.Automation{
		Title: "Cron", Prompt: "\u5904\u7406\u4e8b\u4ef6", Expression: "0 9 * * *", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Automation.GetAutomationInboxToken(ctx, "one", cron.ID); !ent.IsNotFound(err) {
		t.Fatalf("token read on Cron: %v", err)
	}
	if _, err := s.Automation.RotateAutomationInboxToken(ctx, "one", cron.ID); !ent.IsNotFound(err) {
		t.Fatalf("token reset on Cron: %v", err)
	}
	box := s.AutomationSecrets
	s.AutomationSecrets = nil
	if _, err := s.Automation.GetAutomationInboxToken(ctx, "one", rule.ID); !errors.Is(err, automations.ErrAutomationInboxTokenUnreadable) {
		t.Fatalf("read without the encryption key: %v", err)
	}
	if _, err := s.Automation.RotateAutomationInboxToken(ctx, "one", rule.ID); !errors.Is(err, secret.ErrUnavailable) {
		t.Fatalf("reset without the encryption key: %v", err)
	}
	if _, _, err := s.Automation.PutWithCredentials(ctx, "one", draft, ""); !errors.Is(err, secret.ErrUnavailable) {
		t.Fatalf("create without the encryption key: %v", err)
	}
	agenttest.CountTest(t, 1, s.DB.Automation.Query().Where(automation.KindEQ(automation.KindInbox)))
	if _, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, "encryption-disabled", "{}"); err != nil {
		t.Fatalf("receive after failed reset: %v", err)
	}
	if err := s.DB.Automation.UpdateOneID(rule.ID).SetInboxTokenCiphertext([]byte{}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if current, err := s.Automation.GetAutomationInboxToken(ctx, "one", rule.ID); err != nil || current != "" {
		t.Fatalf("read legacy digest-only token: present=%v, error=%v", current != "", err)
	}
	if _, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, "legacy", "{}"); err != nil {
		t.Fatalf("receive with legacy digest-only token: %v", err)
	}
	s.AutomationSecrets = box
	reset, err := s.Automation.RotateAutomationInboxToken(ctx, "one", rule.ID)
	if err != nil || reset == "" || reset == token {
		t.Fatalf("reset legacy token: new=%v, error=%v", reset != "" && reset != token, err)
	}
	if _, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, token, "invalidated", "{}"); !errors.Is(err, automations.ErrAutomationInboxUnauthorized) {
		t.Fatalf("old token accepted after reset: %v", err)
	}
	if _, err := s.Automation.ReceiveAutomationInbox(ctx, rule.ID, reset, "reset", "{}"); err != nil {
		t.Fatalf("new token rejected after reset: %v", err)
	}
	if current, err := s.Automation.GetAutomationInboxToken(ctx, "one", rule.ID); err != nil || current != reset {
		t.Fatalf("read reset token: same=%v, error=%v", current == reset, err)
	}
}

func TestAutomationManualAddAndCronRunNow(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	ctx := t.Context()
	for _, kind := range []string{automations.AutomationCron, automations.AutomationInbox, automations.AutomationIMAP} {
		t.Run(kind, func(t *testing.T) {
			draft := automations.Automation{Kind: kind, Title: kind, Prompt: "\u6309\u4fdd\u5b58\u7684\u4efb\u52a1\u8fd0\u884c", Enabled: true}
			var password string
			switch kind {
			case automations.AutomationCron:
				draft.Expression = "0 9 * * *"
			case automations.AutomationIMAP:
				draft.IMAPHost, draft.IMAPUsername, password = "mail.example.org", "mail@example.org", "password"
			}
			rule, _, err := s.Automation.PutWithCredentials(ctx, "one", draft, password)
			if err != nil {
				t.Fatal(err)
			}
			messageID, err := s.Automation.AddAutomationMessage(ctx, "one", rule.ID, "same-key", "\u4e3b\u9898", "topic", "\u65b0\u589e\u6536\u4ef6")
			if kind == automations.AutomationCron {
				if !errors.Is(err, host.ErrInvalid) {
					t.Fatalf("manual message on Cron: %v", err)
				}
			} else {
				if err != nil || messageID == "" {
					t.Fatalf("manual message: %v", err)
				}
				if repeated, err := s.Automation.AddAutomationMessage(ctx, "one", rule.ID, "same-key", "\u4e3b\u9898", "topic", "\u65b0\u589e\u6536\u4ef6"); err != nil || repeated != messageID {
					t.Fatalf("manual repeat: %s %v", repeated, err)
				}
				if _, err := s.Automation.AddAutomationMessage(ctx, "one", rule.ID, "same-key", "\u4e3b\u9898", "changed", "\u65b0\u589e\u6536\u4ef6"); !errors.Is(err, automations.ErrAutomationInboxConflict) {
					t.Fatalf("modified repeat: %v", err)
				}
				rows, err := s.Automation.ListAutomationMessages(ctx, "one", rule.ID, 0)
				if err != nil || len(rows) != 1 || rows[0].Topic != "topic" || rows[0].Delivered {
					t.Fatalf("manual message state: %+v %v", rows, err)
				}
			}
			rule.Enabled = false
			if rule, err = s.Automation.Put(ctx, "one", rule); err != nil {
				t.Fatal(err)
			}
			if kind != automations.AutomationCron {
				if _, err := s.Automation.AddAutomationMessage(ctx, "one", rule.ID, "new-key", "", "", "\u65b0\u589e\u6536\u4ef6"); !errors.Is(err, automations.ErrAutomationPaused) {
					t.Fatalf("manual add on paused inbox: %v", err)
				}
			}
			if _, err := s.Automation.RunNow(ctx, "two", rule.ID, "same-key"); !ent.IsNotFound(err) {
				t.Fatalf("cross-account run: %v", err)
			}
			runID, err := s.Automation.RunNow(ctx, "one", rule.ID, "same-key")
			if kind != automations.AutomationCron {
				if !errors.Is(err, automations.ErrAutomationRunRequiresCron) || runID != "" {
					t.Fatalf("manual run on %s: %q %v", kind, runID, err)
				}
				agenttest.CountTest(t, 1, s.DB.AutomationRun.Query().Where(automationrun.AutomationIDEQ(rule.ID)))
				legacy := "legacy_manual_run_" + kind
				if err := s.DB.AutomationRun.Create().SetID(legacy).SetAutomationID(rule.ID).SetAccountID("one").
					SetPrompt(rule.Prompt).SetScheduledAt(host.Now()).Exec(ctx); err != nil {
					t.Fatal(err)
				}
				if err := s.Automation.DeliverAutomationRun(ctx, "one", legacy); err != nil {
					t.Fatal(err)
				}
				agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("automation"),
					residentevent.KeyEQ(automationEventKey(t, s, "automation", legacy)), residentevent.BodyEQ(rule.Prompt)))
				return
			}
			if err != nil || runID == "" {
				t.Fatalf("paused manual run: %q %v", runID, err)
			}
			if retry, err := s.Automation.RunNow(ctx, "one", rule.ID, "same-key"); err != nil || retry != runID {
				t.Fatalf("manual run retry: %q %v", retry, err)
			}
			agenttest.CountTest(t, 1, s.DB.AutomationRun.Query().Where(automationrun.AutomationIDEQ(rule.ID),
				automationrun.PromptEQ(rule.Prompt), automationrun.IDEQ(runID)))
			agenttest.CountTest(t, 0, s.DB.AutomationMessage.Query().Where(automationmessage.RunIDEQ(runID)))
			agenttest.CountTest(t, 1, s.DB.Automation.Query().Where(automation.IDEQ(rule.ID), automation.EnabledEQ(false),
				automation.NextAtEQ(rule.Next), automation.ImapLastUIDEQ(0), automation.ImapUIDValidityEQ(0)))
		})
	}
}

func assertDeletedAutomationMessages(t *testing.T, want int, query *ent.AutomationMessageQuery) {
	t.Helper()
	rows, err := query.Where(automationmessage.DeletedAtGT(0), automationmessage.SenderEQ(""),
		automationmessage.SubjectEQ(""), automationmessage.TopicEQ(""), automationmessage.BodyEQ(""),
		automationmessage.RawJSONEQ(""), automationmessage.HasRunWith(automationrun.PromptEQ(""))).All(t.Context())
	if err != nil || len(rows) != want {
		t.Fatalf("deleted automation messages: got %d, want %d: %v", len(rows), want, err)
	}
	for _, row := range rows {
		if len(row.PayloadDigest) != 32 {
			t.Fatalf("message %q lost its payload digest", row.RunID)
		}
	}
}

func TestRetryDeadlineAndSingleDelivery(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	ctx := t.Context()
	rule, err := s.Automation.Put(ctx, "one", automations.Automation{Title: "retry", Kind: automations.AutomationCron, Expression: "0 9 * * *", Prompt: "check inbox", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	key, err := s.Automation.RunNow(ctx, "one", rule.ID, "retry-key")
	if err != nil {
		t.Fatal(err)
	}
	event := automationEventKey(t, s, "automation", key)
	failed := errors.New("rollback delivery")
	once := true
	s.DB.ResidentEvent.Use(func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			result, err := next.Mutate(ctx, m)
			if err == nil && once {
				once = false
				return nil, failed
			}
			return result, err
		})
	})
	if err := s.Automation.DeliverAutomationRuns(ctx); !errors.Is(err, failed) {
		t.Fatalf("failure after enqueue: %v", err)
	}
	agenttest.CountTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.KeyEQ(event)))
	deadline := s.DB.AutomationRun.GetX(ctx, key).NextAttemptAt
	if early, err := s.Automation.ReadyAutomationRuns(ctx, deadline-1); err != nil || len(early) != 0 {
		t.Fatalf("ready before retry: %v %v", early, err)
	}
	due, err := s.Automation.ReadyAutomationRuns(ctx, deadline)
	if err != nil || len(due) != 1 || due[0].ID != key {
		t.Fatalf("due at retry: %v %v", due, err)
	}
	for range 2 {
		if err := s.Automation.DeliverAutomationRun(ctx, "one", key); err != nil {
			t.Fatal(err)
		}
	}
	agenttest.CountTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KeyEQ(event)))
	if !s.DB.AutomationRun.GetX(ctx, key).Delivered {
		t.Fatal("delivery not committed")
	}
}
