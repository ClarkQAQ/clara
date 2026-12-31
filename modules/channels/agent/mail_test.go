package messaging_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	automations "clara/internal/selected/automation/cloud"
	"clara/internal/selected/channels/agent"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
)

func TestPersonalMailboxTools(t *testing.T) {
	s := agenttest.TestAutomationService(t)
	ctx := t.Context()
	j, _ := agenttest.SupervisorTest(t, s)
	items, _ := s.Tools.Assemble(j)
	ordinary, _ := s.Tools.Assemble(turnstate.Job{
		Identity: turnstate.Identity{Kind: "ordinary", Account: "one", Conversation: agenttest.OrdinaryTest(t, s).ID},
	})
	for _, item := range ordinary {
		name := item.Info().Name
		if strings.HasPrefix(name, "clara__inbox__") || strings.HasPrefix(name, "clara__outbox__") {
			t.Fatalf("mailbox tool available in ordinary session: %s", name)
		}
	}
	rule, _, err := s.Automation.PutWithCredentials(ctx, "one", automations.Automation{Kind: automations.AutomationInbox, Title: "Inbox", Prompt: "Triage", Enabled: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	const channel = "telegram-personal"
	for i := range automations.AutomationMessagePageSize + 2 {
		if _, err := s.Automation.AddAutomationMessage(ctx, "one", rule.ID, fmt.Sprint("manual-", i), "subject", "topic", fmt.Sprint("Letter ", i)); err != nil {
			t.Fatal(err)
		}
		if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			row := tx.Message.Create().SetConversationID(j.Conversation).SetTurnID(j.Turn).SetRole("assistant").
				SetKey(fmt.Sprint("message-", i)).SetChannelID(channel).SetChannelLabel("Reader").SetDeliveryState("delivered").SetCreatedAt(host.Now())
			_, err := chatlog.CreateMessageBatch(ctx, tx, row, fmt.Sprint("Sent ", i), []chatlog.MessageAttachment{{Name: "a.txt", Path: "/mnt/a.txt"}, {Name: "b.txt", Path: "/mnt/b.txt"}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	type page struct {
		Messages []struct {
			ID      string `json:"message_id"`
			Channel string `json:"channel"`
			Read    bool   `json:"read"`
			Summary string `json:"summary"`
		} `json:"messages"`
		Next int64 `json:"next_before"`
	}
	other, err := s.Conversations.Ensure(ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	foreign, _ := s.Tools.Assemble(turnstate.Job{Identity: turnstate.Identity{Kind: "clara", Account: "two", Conversation: other.ID}})
	for _, box := range []string{"inbox", "outbox"} {
		name := "clara__" + box + "__"
		args := map[string]any{"source": "manual", "read": false, "query": "LETTER"}
		if box == "outbox" {
			args = map[string]any{"channel": chatlog.ModelChannelReference(channel), "recipient": "reader", "status": "delivered", "query": "SENT"}
		}
		get := func() page {
			return agenttest.ProjectToolValue[page](t, agenttest.InvokeCatalog(t, items, name+"list", "page", args))
		}
		first := get()
		if len(first.Messages) != automations.AutomationMessagePageSize || first.Next == 0 {
			t.Fatalf("%s first: %+v", box, first)
		}
		args["before"] = first.Next
		last := get()
		if len(last.Messages) != 2 || last.Next != 0 {
			t.Fatalf("%s last: %+v", box, last)
		}
		delete(args, "before")
		id := first.Messages[0].ID
		if get().Messages[0].ID != id {
			t.Fatal("listing changed the unread set")
		}
		in := map[string]string{"message_id": id}
		if r := agenttest.InvokeCatalog(t, foreign, name+"read", "foreign", in); !r.IsError {
			t.Fatalf("foreign read succeeded: %+v", r)
		}
		r := agenttest.InvokeCatalog(t, items, name+"read", "read", in)
		if box == "inbox" {
			mail := agenttest.ProjectToolValue[messaging.InboxReadResult](t, r)
			if mail.AutomationID != rule.ID || mail.Task != "Triage" || mail.Source != "manual" || !strings.Contains(first.Messages[0].Summary, "Letter") || !strings.Contains(string(mail.Message), "Letter") || get().Messages[0].ID == id {
				t.Fatal(r)
			}
		} else {
			var out struct {
				Attachments []chatlog.MessageAttachment `json:"attachments"`
				Channel     string                      `json:"channel"`
			}
			if err := json.Unmarshal([]byte(r.Content), &out); err != nil || len(out.Attachments) != 2 || out.Channel != chatlog.ModelChannelReference(channel) || !strings.HasPrefix(id, "#") {
				t.Fatal(r, err)
			}
		}
	}
}
