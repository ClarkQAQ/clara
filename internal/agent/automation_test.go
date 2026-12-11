package agent

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/automation"
	"clara/internal/db/ent/automationmessage"
	"clara/internal/db/ent/automationrun"
	"clara/internal/db/ent/residentagent"
	"clara/internal/db/ent/residentevent"
	"clara/internal/db/ent/run"
	"clara/internal/id"
	"clara/internal/secret"
)

func testAutomationService(t *testing.T) *Service {
	t.Helper()
	s := testService(t)
	var err error
	s.AutomationSecrets, err = secret.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func automationEventKey(t *testing.T, service *Service, account, runID string) string {
	t.Helper()
	clara, err := service.Clara.Ensure(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	return id.Derive("event", "resident", clara.ID+":automation:"+runID)
}

func TestAutomationInboxPaginationAndClaraDispatch(t *testing.T) {
	s := testAutomationService(t)
	ctx := t.Context()
	rule, token, err := s.PutAutomationWithCredentials(ctx, "one", Automation{
		Kind: AutomationInbox, Title: "\u6536\u4ef6\u7bb1", Prompt: "\u6c47\u603b\u4e8b\u4ef6", Enabled: true,
	}, "")
	if err != nil || token == "" {
		t.Fatalf("create inbox: %v, token set=%v", err, token != "")
	}
	const payloadFormat = "{\"from\":\"API\",\"subject\":\"\u901a\u77e5 %d\",\"body\":\"\u6b63\u6587\",\"marker\":\"{{.Task}}\",\"number\":1e900}" + "\n "
	var firstID string
	for number := range AutomationMessagePageSize + 2 {
		body := fmt.Sprintf(payloadFormat, number)
		messageID, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, fmt.Sprint(number), body)
		if err != nil {
			t.Fatal(err)
		}
		if number == 0 {
			firstID = messageID
		}
	}
	rule.Enabled = false
	if _, err := s.PutAutomation(ctx, "one", rule); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, "new", `null`); !errors.Is(err, ErrAutomationPaused) {
		t.Fatalf("paused inbox accepted new message: %v", err)
	}
	if retry, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, "0", fmt.Sprintf(payloadFormat, 0)); err != nil || retry != firstID {
		t.Fatalf("paused inbox retry returned %q and %v", retry, err)
	}
	if _, err := s.ListAutomationMessages(ctx, "two", rule.ID, 0); !ent.IsNotFound(err) {
		t.Fatalf("cross-account history: %v", err)
	}
	page, err := s.ListAutomationMessages(ctx, "one", rule.ID, 0)
	if err != nil || len(page) != AutomationMessagePageSize+1 || page[0].Delivered || page[0].From != "API" || page[0].Subject != "\u901a\u77e5 21" {
		t.Fatalf("first page of length %d: %v", len(page), err)
	}
	if err := s.tickAutomations(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.tickAutomations(ctx); err != nil {
		t.Fatal(err)
	}
	older, err := s.ListAutomationMessages(ctx, "one", rule.ID, page[AutomationMessagePageSize-1].Cursor)
	if err != nil || len(older) != 2 || older[1].ID != firstID || !older[1].Delivered || older[1].ReadByClara || older[1].Body != "\u6b63\u6587" {
		t.Fatalf("older page: %+v, %v", older, err)
	}
	eventBody, err := s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("automation"), residentevent.KeyEQ(automationEventKey(t, s, "one", firstID)),
		residentevent.HasAgentWith(residentagent.AccountIDEQ("one"))).Select(residentevent.FieldBody).String(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(eventBody, rule.Prompt+"\n\nThe following JSON comes from the HTTP inbox.") ||
		!strings.HasSuffix(eventBody, "\n"+fmt.Sprintf(payloadFormat, 0)) {
		t.Fatalf("unexpected Clara input: %q", eventBody)
	}
	countTest(t, AutomationMessagePageSize+2, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("automation")))

	clara, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	j := nextJob(t, s, clara.ID)
	state, err := s.begin(ctx, j)
	if err != nil || state == nil {
		t.Fatalf("begin Clara run: %v", err)
	}
	if _, err := s.receive(ctx, j, state); err != nil {
		t.Fatal(err)
	}
	older, err = s.ListAutomationMessages(ctx, "one", rule.ID, page[AutomationMessagePageSize-1].Cursor)
	if err != nil || len(older) != 2 || older[1].ID != firstID || !older[1].ReadByClara || older[1].ReadAt != 0 {
		t.Fatalf("Clara receipt after reading the input: %+v, %v", older, err)
	}
	legacyEventKey := clara.ID + ":automation:" + firstID
	if err := s.DB.ResidentEvent.Update().Where(residentevent.KeyEQ(automationEventKey(t, s, "one", firstID))).SetKey(legacyEventKey).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	older, err = s.ListAutomationMessages(ctx, "one", rule.ID, page[AutomationMessagePageSize-1].Cursor)
	if err != nil || len(older) != 2 || older[1].ID != firstID || !older[1].ReadByClara {
		t.Fatalf("legacy Clara receipt after reading the input: %+v, %v", older, err)
	}

	if _, _, err := s.ListAutomationRuns(ctx, "two", rule.ID, ""); !ent.IsNotFound(err) {
		t.Fatalf("cross-account run history: %v", err)
	}
	first, before, err := s.ListAutomationRuns(ctx, "one", rule.ID, "")
	if err != nil || len(first) != AutomationMessagePageSize || before != first[len(first)-1].ID {
		t.Fatalf("first run history page: %v, cursor %q, %v", first, before, err)
	}
	last, next, err := s.ListAutomationRuns(ctx, "one", rule.ID, before)
	if err != nil || next != "" || len(last) != 2 {
		t.Fatalf("second run history page: %v, cursor %q, %v", last, next, err)
	}
	if err := s.DB.Run.UpdateOneID(j.turn).SetState(run.StateCompleted).SetFinishedAt(12345).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	records, _, err := s.ListAutomationRuns(ctx, "one", rule.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	tail, _, err := s.ListAutomationRuns(ctx, "one", rule.ID, before)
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

	ordinary := ordinaryTest(t, s)
	if _, err := s.Send(ctx, "one", ordinary.ID, "run automation", "", "no-ordinary", "automation"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ordinary agent accepted automation: %v", err)
	}
}

func TestAutomationIMAPPollPreservesCursorOnPasswordChange(t *testing.T) {
	s := testAutomationService(t)
	ctx := t.Context()
	rule, _, err := s.PutAutomationWithCredentials(ctx, "one", Automation{
		Kind: AutomationIMAP, Title: "\u90ae\u4ef6", Prompt: "\u5f52\u6863\u90ae\u4ef6", Enabled: true,
		IMAPHost: "mail.example.org", IMAPUsername: "me@example.org",
	}, "original password")
	if err != nil || !rule.IMAPHasPassword || rule.IMAPPort != 993 || rule.IMAPMailbox != "INBOX" {
		t.Fatalf("create IMAP: %+v %v", rule, err)
	}
	polls, err := s.DueAutomationIMAPPolls(ctx, now())
	if err != nil || len(polls) != 1 {
		t.Fatalf("initial poll: %v, count %d", err, len(polls))
	}
	if err := s.CommitAutomationIMAPPoll(ctx, polls[0], 1, 7, 0, nil, ""); err != nil {
		t.Fatal(err)
	}
	polls, err = s.DueAutomationIMAPPolls(ctx, now())
	if err != nil || len(polls) != 1 || polls[0].IMAPLastUID != 7 {
		t.Fatalf("poll with baseline: %v, count %d", err, len(polls))
	}
	old := polls[0]
	if _, _, err := s.PutAutomationWithCredentials(ctx, "one", rule, "rotated password"); err != nil {
		t.Fatal(err)
	}
	mail := AutomationIMAPMessage{UID: 8, From: "me@example.org", Subject: "\u66f4\u65b0", Body: "\u90ae\u4ef6\u6b63\u6587", BodyStatus: "truncated"}
	if err := s.CommitAutomationIMAPPoll(ctx, old, 1, 8, 0, []AutomationIMAPMessage{mail}, ""); err != nil {
		t.Fatal(err)
	}
	countTest(t, 0, s.DB.AutomationMessage.Query())
	polls, err = s.DueAutomationIMAPPolls(ctx, now())
	if err != nil || len(polls) != 1 || polls[0].IMAPLastUID != 7 || polls[0].TriggerRevision == old.TriggerRevision {
		t.Fatalf("poll after password change: %v, count %d", err, len(polls))
	}
	if err := s.CommitAutomationIMAPPoll(ctx, polls[0], 1, 8, 0, []AutomationIMAPMessage{mail}, ""); err != nil {
		t.Fatal(err)
	}
	stored, err := s.ListAutomationMessages(ctx, "one", rule.ID, 0)
	if err != nil || len(stored) != 1 || stored[0].BodyStatus != "truncated" || stored[0].Body != mail.Body {
		t.Fatalf("stored message: %+v, %v", stored, err)
	}
	if canceled, err := s.DeleteAutomationMessage(ctx, "one", rule.ID, stored[0].ID); err != nil || !canceled {
		t.Fatalf("delete pending IMAP message: %v %v", canceled, err)
	}
	if err := s.DB.Automation.UpdateOneID(rule.ID).SetImapLastUID(7).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	polls, err = s.DueAutomationIMAPPolls(ctx, now())
	if err != nil || len(polls) != 1 {
		t.Fatalf("poll with repeated UID: %v, count %d", err, len(polls))
	}
	next := mail
	next.UID = 9
	if err := s.CommitAutomationIMAPPoll(ctx, polls[0], 1, 9, 0, []AutomationIMAPMessage{mail, next}, ""); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.ListAutomationMessages(ctx, "one", rule.ID, 0); err != nil || len(rows) != 1 || rows[0].ID == stored[0].ID {
		t.Fatalf("repeated IMAP UID restored deleted message: %+v %v", rows, err)
	}
	rule.IMAPHost = "other.example.org"
	if _, err := s.PutAutomation(ctx, "one", rule); !errors.Is(err, ErrInvalid) {
		t.Fatalf("credential reused for different server: %v", err)
	}
	if _, _, err := s.PutAutomationWithCredentials(ctx, "one", rule, "other password"); err != nil {
		t.Fatal(err)
	}
	polls, err = s.DueAutomationIMAPPolls(ctx, now())
	if err != nil || len(polls) != 1 || polls[0].IMAPLastUID != 0 || polls[0].IMAPUIDValidity != 0 {
		t.Fatalf("poll after endpoint change: %v, count %d", err, len(polls))
	}
	if err := s.DB.Account.UpdateOneID("one").SetDisabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitAutomationIMAPPoll(ctx, polls[0], 1, 8, 0, []AutomationIMAPMessage{mail}, ""); err != nil {
		t.Fatal(err)
	}
	if disabled, err := s.DueAutomationIMAPPolls(ctx, now()); err != nil || len(disabled) != 0 {
		t.Fatalf("disabled account polling: %v, count %d", err, len(disabled))
	}
	if err := s.deliverAutomationRuns(ctx); err != nil {
		t.Fatal(err)
	}
	countTest(t, 2, s.DB.AutomationMessage.Query())
	countTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("automation")))
	countTest(t, 1, s.DB.AutomationRun.Query().Where(automationrun.NextAttemptAtGT(time.Now().UnixMilli())))
}

func TestAutomationInboxReadAndDeletePreserveReceipt(t *testing.T) {
	s := testAutomationService(t)
	ctx := t.Context()
	rule, token, err := s.PutAutomationWithCredentials(ctx, "one", Automation{
		Kind: AutomationInbox, Title: "\u6536\u4ef6\u7bb1", Prompt: "\u6c47\u603b\u4e8b\u4ef6", Enabled: true,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	const raw = "{\"topic\":\"\u6784\u5efa\",\"from\":\"CI\",\"subject\":\"\u56de\u5f52\",\"body\":\"\u91cd\u8dd1\u9a8c\u8bc1\"}"
	beforeDelivery, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, "before-delivery", raw)
	if err != nil {
		t.Fatal(err)
	}
	const legacyReadAt = 321
	if err := s.DB.AutomationMessage.Update().Where(automationmessage.RunIDEQ(beforeDelivery)).
		SetPayloadDigest([]byte{}).SetReadAt(legacyReadAt).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckAutomationMessageAccess(ctx, "two", rule.ID, beforeDelivery); !ent.IsNotFound(err) {
		t.Fatalf("cross-account access: %v", err)
	}
	if err := s.CheckAutomationMessageAccess(ctx, "one", "different-rule", beforeDelivery); !ent.IsNotFound(err) {
		t.Fatalf("cross-rule access: %v", err)
	}
	if err := s.CheckAutomationMessageAccess(ctx, "one", rule.ID, beforeDelivery); err != nil {
		t.Fatal(err)
	}
	messages, err := s.ListAutomationMessages(ctx, "one", rule.ID, 0)
	if err != nil || len(messages) != 1 || messages[0].ReadAt != legacyReadAt || messages[0].ReadByClara || messages[0].Delivered ||
		messages[0].Topic != "\u6784\u5efa" || messages[0].From != "CI" {
		t.Fatalf("message previously read by a viewer: %+v, %v", messages, err)
	}
	selected, err := s.readyAutomationRuns(ctx, now())
	if err != nil || len(selected) != 1 || selected[0].ID != beforeDelivery {
		t.Fatalf("expected dispatcher candidate: %+v, %v", selected, err)
	}
	if _, err := s.DeleteAutomationMessage(ctx, "two", rule.ID, beforeDelivery); !ent.IsNotFound(err) {
		t.Fatalf("cross-account deletion: %v", err)
	}
	for range 2 {
		if canceled, err := s.DeleteAutomationMessage(ctx, "one", rule.ID, beforeDelivery); err != nil || !canceled {
			t.Fatalf("delete pending message: %v %v", canceled, err)
		}
	}
	if err := s.deliverAutomationRun(ctx, selected[0].AccountID, selected[0].ID); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.readyAutomationRuns(ctx, now()); err != nil || len(rows) != 0 {
		t.Fatalf("canceled candidates: %+v, %v", rows, err)
	}
	countTest(t, 0, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("automation")))
	if err := s.CheckAutomationMessageAccess(ctx, "one", rule.ID, beforeDelivery); !ent.IsNotFound(err) {
		t.Fatalf("access deleted message: %v", err)
	}

	afterDelivery, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, "after-delivery", raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.deliverAutomationRuns(ctx); err != nil {
		t.Fatal(err)
	}
	messages, err = s.ListAutomationMessages(ctx, "one", rule.ID, 0)
	if err != nil || len(messages) != 1 || messages[0].ReadByClara || messages[0].ID != afterDelivery || !messages[0].Delivered {
		t.Fatalf("delivery incorrectly changed read state: %+v, %v", messages, err)
	}
	for range 2 {
		if canceled, err := s.DeleteAutomationMessage(ctx, "one", rule.ID, afterDelivery); err != nil || canceled {
			t.Fatalf("delete delivered message: %v %v", canceled, err)
		}
	}
	countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("automation"),
		residentevent.KeyEQ(automationEventKey(t, s, "one", afterDelivery)), residentevent.BodyContains("\u91cd\u8dd1\u9a8c\u8bc1")))
	assertDeletedAutomationMessages(t, 2, s.DB.AutomationMessage.Query().Where(automationmessage.BodyStatusEQ("")))
	if rows, err := s.ListAutomationMessages(ctx, "one", rule.ID, 0); err != nil || len(rows) != 0 {
		t.Fatalf("deleted messages still listed: %+v %v", rows, err)
	}
	rule.Enabled = false
	if _, err := s.PutAutomation(ctx, "one", rule); err != nil {
		t.Fatal(err)
	}
	for key, originalID := range map[string]string{"before-delivery": beforeDelivery, "after-delivery": afterDelivery} {
		if replay, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, key, raw); err != nil || replay != originalID {
			t.Fatalf("replay after deletion: %q %v", replay, err)
		}
		if _, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, key, raw+" "); !errors.Is(err, ErrAutomationInboxConflict) {
			t.Fatalf("replay changed raw data: %v", err)
		}
	}
}

func TestAutomationInboxDeleteCompetesWithDispatch(t *testing.T) {
	s := testAutomationService(t)
	ctx := t.Context()
	rule, token, err := s.PutAutomationWithCredentials(ctx, "one", Automation{
		Kind: AutomationInbox, Title: "\u7ade\u4e89\u6d4b\u8bd5", Prompt: "\u6c47\u603b\u4e8b\u4ef6", Enabled: true,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Clara.Ensure(ctx, "one"); err != nil {
		t.Fatal(err)
	}

	const entries = 8
	const raw = "{\"topic\":\"\u6784\u5efa\",\"from\":\"CI\",\"subject\":\"\u56de\u5f52\",\"body\":\"\u91cd\u8dd1\u9a8c\u8bc1\"}"
	for index := range entries {
		key := fmt.Sprintf("race-%d", index)
		messageID, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, key, raw)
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
			canceled, deleteErr = s.DeleteAutomationMessage(ctx, "one", rule.ID, messageID)
		})
		competitors.Go(func() {
			ready <- struct{}{}
			<-start
			dispatchErr = s.deliverAutomationRun(ctx, "one", messageID)
		})
		<-ready
		<-ready
		close(start)
		competitors.Wait()
		if deleteErr != nil || dispatchErr != nil {
			t.Fatalf("entry %d: deletion error %v, dispatch error %v", index, deleteErr, dispatchErr)
		}
		eventID := automationEventKey(t, s, "one", messageID)
		hasEvent, err := s.DB.ResidentEvent.Query().Where(residentevent.KeyEQ(eventID)).Exist(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if canceled == hasEvent {
			t.Fatalf("entry %d: deletion canceled=%v, Clara event exists=%v", index, canceled, hasEvent)
		}
		if replay, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, key, raw); err != nil || replay != messageID {
			t.Fatalf("entry %d replay: %q %v", index, replay, err)
		}
	}
	if messages, err := s.ListAutomationMessages(ctx, "one", rule.ID, 0); err != nil || len(messages) != 0 {
		t.Fatalf("deleted entries in inbox: %+v %v", messages, err)
	}
	if pending, err := s.readyAutomationRuns(ctx, now()); err != nil || len(pending) != 0 {
		t.Fatalf("deleted entries still dispatchable: %+v %v", pending, err)
	}
	assertDeletedAutomationMessages(t, entries, s.DB.AutomationMessage.Query().Where(automationmessage.AutomationIDEQ(rule.ID)))
}

func TestAutomationInboxCredentialReadResetAndLegacyAuthentication(t *testing.T) {
	s := testAutomationService(t)
	ctx := t.Context()
	draft := Automation{Kind: AutomationInbox, Title: "\u6536\u4ef6\u7bb1", Prompt: "\u5904\u7406\u4e8b\u4ef6", Enabled: true}
	rule, token, err := s.PutAutomationWithCredentials(ctx, "one", draft, "")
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
	if current, err := s.GetAutomationInboxToken(ctx, "one", rule.ID); err != nil || current != token {
		t.Fatalf("read inbox token: same=%v, error=%v", current == token, err)
	}
	if _, err := s.GetAutomationInboxToken(ctx, "two", rule.ID); !ent.IsNotFound(err) {
		t.Fatalf("cross-account token read: %v", err)
	}
	if _, err := s.RotateAutomationInboxToken(ctx, "two", rule.ID); !ent.IsNotFound(err) {
		t.Fatalf("cross-account token reset: %v", err)
	}
	cron, err := s.PutAutomation(ctx, "one", Automation{
		Title: "Cron", Prompt: "\u5904\u7406\u4e8b\u4ef6", Expression: "0 9 * * *", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAutomationInboxToken(ctx, "one", cron.ID); !ent.IsNotFound(err) {
		t.Fatalf("token read on Cron: %v", err)
	}
	if _, err := s.RotateAutomationInboxToken(ctx, "one", cron.ID); !ent.IsNotFound(err) {
		t.Fatalf("token reset on Cron: %v", err)
	}
	box := s.AutomationSecrets
	s.AutomationSecrets = nil
	if _, err := s.GetAutomationInboxToken(ctx, "one", rule.ID); !errors.Is(err, ErrAutomationInboxTokenUnreadable) {
		t.Fatalf("read without the encryption key: %v", err)
	}
	if _, err := s.RotateAutomationInboxToken(ctx, "one", rule.ID); !errors.Is(err, secret.ErrUnavailable) {
		t.Fatalf("reset without the encryption key: %v", err)
	}
	if _, _, err := s.PutAutomationWithCredentials(ctx, "one", draft, ""); !errors.Is(err, secret.ErrUnavailable) {
		t.Fatalf("create without the encryption key: %v", err)
	}
	countTest(t, 1, s.DB.Automation.Query().Where(automation.KindEQ(automation.KindInbox)))
	if _, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, "encryption-disabled", "{}"); err != nil {
		t.Fatalf("receive after failed reset: %v", err)
	}
	if err := s.DB.Automation.UpdateOneID(rule.ID).SetInboxTokenCiphertext([]byte{}).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if current, err := s.GetAutomationInboxToken(ctx, "one", rule.ID); err != nil || current != "" {
		t.Fatalf("read legacy digest-only token: present=%v, error=%v", current != "", err)
	}
	if _, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, "legacy", "{}"); err != nil {
		t.Fatalf("receive with legacy digest-only token: %v", err)
	}
	s.AutomationSecrets = box
	reset, err := s.RotateAutomationInboxToken(ctx, "one", rule.ID)
	if err != nil || reset == "" || reset == token {
		t.Fatalf("reset legacy token: new=%v, error=%v", reset != "" && reset != token, err)
	}
	if _, err := s.ReceiveAutomationInbox(ctx, rule.ID, token, "invalidated", "{}"); !errors.Is(err, ErrAutomationInboxUnauthorized) {
		t.Fatalf("old token accepted after reset: %v", err)
	}
	if _, err := s.ReceiveAutomationInbox(ctx, rule.ID, reset, "reset", "{}"); err != nil {
		t.Fatalf("new token rejected after reset: %v", err)
	}
	if current, err := s.GetAutomationInboxToken(ctx, "one", rule.ID); err != nil || current != reset {
		t.Fatalf("read reset token: same=%v, error=%v", current == reset, err)
	}
}

func TestAutomationManualAddAndCronRunNow(t *testing.T) {
	s := testAutomationService(t)
	ctx := t.Context()
	for _, kind := range []string{AutomationCron, AutomationInbox, AutomationIMAP} {
		t.Run(kind, func(t *testing.T) {
			draft := Automation{Kind: kind, Title: kind, Prompt: "\u6309\u4fdd\u5b58\u7684\u4efb\u52a1\u8fd0\u884c", Enabled: true}
			var password string
			switch kind {
			case AutomationCron:
				draft.Expression = "0 9 * * *"
			case AutomationIMAP:
				draft.IMAPHost, draft.IMAPUsername, password = "mail.example.org", "mail@example.org", "password"
			}
			rule, _, err := s.PutAutomationWithCredentials(ctx, "one", draft, password)
			if err != nil {
				t.Fatal(err)
			}
			messageID, err := s.AddAutomationMessage(ctx, "one", rule.ID, "same-key", "\u4e3b\u9898", "topic", "\u65b0\u589e\u6536\u4ef6")
			if kind == AutomationCron {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("manual message on Cron: %v", err)
				}
			} else {
				if err != nil || messageID == "" {
					t.Fatalf("manual message: %v", err)
				}
				if repeated, err := s.AddAutomationMessage(ctx, "one", rule.ID, "same-key", "\u4e3b\u9898", "topic", "\u65b0\u589e\u6536\u4ef6"); err != nil || repeated != messageID {
					t.Fatalf("manual repeat: %s %v", repeated, err)
				}
				if _, err := s.AddAutomationMessage(ctx, "one", rule.ID, "same-key", "\u4e3b\u9898", "changed", "\u65b0\u589e\u6536\u4ef6"); !errors.Is(err, ErrAutomationInboxConflict) {
					t.Fatalf("modified repeat: %v", err)
				}
				rows, err := s.ListAutomationMessages(ctx, "one", rule.ID, 0)
				if err != nil || len(rows) != 1 || rows[0].Topic != "topic" || rows[0].ReadAt != 0 || rows[0].Delivered {
					t.Fatalf("manual message state: %+v %v", rows, err)
				}
			}
			rule.Enabled = false
			if rule, err = s.PutAutomation(ctx, "one", rule); err != nil {
				t.Fatal(err)
			}
			if kind != AutomationCron {
				if _, err := s.AddAutomationMessage(ctx, "one", rule.ID, "new-key", "", "", "\u65b0\u589e\u6536\u4ef6"); !errors.Is(err, ErrAutomationPaused) {
					t.Fatalf("manual add on paused inbox: %v", err)
				}
			}
			if _, err := s.RunAutomationNow(ctx, "two", rule.ID, "same-key"); !ent.IsNotFound(err) {
				t.Fatalf("cross-account run: %v", err)
			}
			runID, err := s.RunAutomationNow(ctx, "one", rule.ID, "same-key")
			if kind != AutomationCron {
				if !errors.Is(err, ErrAutomationRunRequiresCron) || runID != "" {
					t.Fatalf("manual run on %s: %q %v", kind, runID, err)
				}
				countTest(t, 1, s.DB.AutomationRun.Query().Where(automationrun.AutomationIDEQ(rule.ID)))
				legacy := "legacy_manual_run_" + kind
				if err := s.DB.AutomationRun.Create().SetID(legacy).SetAutomationID(rule.ID).SetAccountID("one").
					SetPrompt(rule.Prompt).SetScheduledAt(now()).Exec(ctx); err != nil {
					t.Fatal(err)
				}
				if err := s.deliverAutomationRun(ctx, "one", legacy); err != nil {
					t.Fatal(err)
				}
				countTest(t, 1, s.DB.ResidentEvent.Query().Where(residentevent.KindEQ("automation"),
					residentevent.KeyEQ(automationEventKey(t, s, "one", legacy)), residentevent.BodyEQ(rule.Prompt)))
				return
			}
			if err != nil || runID == "" {
				t.Fatalf("paused manual run: %q %v", runID, err)
			}
			if retry, err := s.RunAutomationNow(ctx, "one", rule.ID, "same-key"); err != nil || retry != runID {
				t.Fatalf("manual run retry: %q %v", retry, err)
			}
			countTest(t, 1, s.DB.AutomationRun.Query().Where(automationrun.AutomationIDEQ(rule.ID),
				automationrun.PromptEQ(rule.Prompt), automationrun.IDEQ(runID)))
			countTest(t, 0, s.DB.AutomationMessage.Query().Where(automationmessage.RunIDEQ(runID)))
			countTest(t, 1, s.DB.Automation.Query().Where(automation.IDEQ(rule.ID), automation.EnabledEQ(false),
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
