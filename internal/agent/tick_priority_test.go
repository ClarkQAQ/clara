package agent

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"clara/ent/cloud/message"
	"clara/ent/cloud/residentagent"
	"clara/internal/testutil"
	"clara/pkg/model"
)

func TestAgentTickYieldsBeforeEffects(t *testing.T) {
	for _, source := range []string{"steer", "channel", "queue", "paused", "after_send"} {
		t.Run(source, func(t *testing.T) {
			s, chat, _ := testAgentTickOwner(t)
			ctx := t.Context()
			follow, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: "release"})
			if err != nil {
				t.Fatal(err)
			}
			claim := requireTickClaim(t, s, "tick-input", now())
			language := &capturedPromptModel{reply: func(ctx context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				if step == 1 && source == "after_send" {
					return webFixtureCall("message_send", `{"channel":"web","text":"sent"}`), nil
				}
				if step == 1 || source == "after_send" && step == 2 {
					switch source {
					case "channel":
						if _, err := s.Send(ctx, "one", chat.ID, "input", "", "channel-1", "channel"); err != nil {
							t.Fatal(err)
						}
					case "queue":
						submitTest(t, s, chat.ID, "input", "queue")
					default:
						submitTest(t, s, chat.ID, "input", "steer")
						if source == "paused" {
							if err := s.DB.Conversation.UpdateOneID(chat.ID).SetQueuePaused(true).Exec(ctx); err != nil {
								t.Fatal(err)
							}
						}
					}
					if source == "after_send" {
						return webFixtureCall(reportTickToolName, `{"summary":"already sent"}`), nil
					}
					return webFixtureCall("message_send", `{"channel":"web","text":"sent"}`), nil
				}
				return residentTextStream(""), nil
			}}
			s.Model = language
			s.executeAgentTick(ctx, ctx, claim)
			status, err := s.ListAgentTicks(ctx, "one", 0)
			if err != nil || len(status.Runs) != 1 {
				t.Fatalf("status %+v, %v", status, err)
			}
			messages := s.DB.Message.Query().Where(message.TurnIDEQ(claim.input.ID), message.RoleEQ("assistant"))
			if source != "steer" && source != "channel" {
				if status.Runs[0].Reason != "organization_completed" {
					t.Fatalf("unexpected yield %+v", status)
				}
				countTest(t, 1, messages)
				return
			}
			if status.Runs[0].Reason != "foreground_input" || len(language.calls) != 1 {
				t.Fatalf("late yield %d calls, %+v", len(language.calls), status)
			}
			countTest(t, 0, messages)
			row, err := s.DB.AgentTickSubscription.Get(ctx, follow.ID)
			if err != nil || !row.Requested {
				t.Fatalf("lost follow %+v, %v", row, err)
			}
			if err := s.promoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.Clara.promoteEvents(ctx); err != nil {
				t.Fatal(err)
			}
			inputs, err := pendingRunInputs(ctx, s.DB.Client, nextJob(t, s, chat.ID), "")
			if err != nil || len(inputs) != 1 || inputs[0].Body != "input" {
				t.Fatalf("lost foreground input %+v, %v", inputs, err)
			}
		})
	}
}

func TestAgentTickConditionalExtraCheck(t *testing.T) {
	testAgentTickDatabases(t, checkAgentTickConditionalExtraCheck)
}

func checkAgentTickConditionalExtraCheck(t *testing.T, s *Service) {
	ctx := t.Context()
	chat, err := s.Clara.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	at := now()
	if err := s.initializeAgentTickSchedules(ctx, at); err != nil {
		t.Fatal(err)
	}
	interval := s.Limits().TickInterval.Milliseconds()
	at += interval
	report := tickResidentResult{tickOrganizationReport: tickOrganizationReport{NextAfter: time.Minute, OnlyIfNewMessages: true}}
	first := requireTickClaim(t, s, "regular", at)
	if err := s.finishAgentTick(ctx, first, report, nil, at); err != nil {
		t.Fatal(err)
	}
	if claim, err := s.claimAgentTick(ctx, "one", "extra", at+time.Minute.Milliseconds()); err != nil || claim != nil {
		t.Fatalf("expected no model call %+v, %v", claim, err)
	}
	requireTickStatus(t, s, at+interval, "discarded", "no_new_messages")
	at += interval
	second := requireTickClaim(t, s, "regular2", at)
	if err := s.DB.Message.Create().SetKey("new-input").SetConversationID(chat.ID).SetTurnID("").SetRole("channel").SetBody("arrived during check").SetCreatedAt(at).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.finishAgentTick(ctx, second, report, nil, at); err != nil {
		t.Fatal(err)
	}
	third := requireTickClaim(t, s, "changed", at+time.Minute.Milliseconds())
	if third.inputSequence <= second.inputSequence {
		t.Fatalf("claim did not see input %d", third.inputSequence)
	}
	if err := s.interruptAgentTick(ctx, third, at+time.Minute.Milliseconds()+1); err != nil {
		t.Fatal(err)
	}
	requireTickStatus(t, s, at+interval, "interrupted", "server_restarted")
	agent, err := s.DB.ResidentAgent.Get(ctx, third.agentID)
	if err != nil || agent.TickLocalSequence != second.inputSequence {
		t.Fatalf("restart consumed input %+v, %v", agent, err)
	}
	at += interval
	fourth := requireTickClaim(t, s, "restart", at)
	if err := s.finishAgentTick(ctx, fourth, report, nil, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutTickSubscription(ctx, "one", TickSubscription{Target: "external news"}); err != nil {
		t.Fatal(err)
	}
	if claim := requireTickClaim(t, s, "follow", at+1); len(claim.input.PendingFollows) != 1 {
		t.Fatal("conditional check hid external follow")
	}
}

func TestAgentTickDispatchSkipsBusyFirstPage(t *testing.T) {
	s, ready, _ := testAgentTickOwner(t)
	ctx := t.Context()
	at := now()
	for i := range tickDispatchBatch {
		account := fmt.Sprintf("busy%d", i)
		if err := testutil.Account(ctx, s.DB, account, account+"@example.test"); err != nil {
			t.Fatal(err)
		}
		chat, err := s.Clara.Ensure(ctx, account)
		if err != nil {
			t.Fatal(err)
		}
		s.runningConversations[chat.ID] = true
	}
	s.DB.ResidentAgent.Update().SetTickNextAt(at - 1).ExecX(ctx)
	s.DB.ResidentAgent.Update().Where(residentagent.ConversationIDEQ(ready.ID)).SetTickNextAt(at).ExecX(ctx)
	var workers sync.WaitGroup
	if err := s.dispatchAgentTicks(ctx, at, &workers); err != nil {
		t.Fatal(err)
	}
	workers.Wait()
	status, err := s.ListAgentTicks(ctx, "one", 0)
	if err != nil || len(status.Runs) != 1 || status.Running {
		t.Fatalf("runnable account starved: %+v %v", status, err)
	}
}

func TestTickReviewsAreReadOnly(t *testing.T) {
	for _, action := range []string{"report", "reviews", "review"} {
		call := model.ToolCall{Name: "manage_conversations", Input: promptJSON(map[string]string{"action": action})}
		if tickToolMayNeedRecovery(call) != (action == "review") {
			t.Fatalf("incorrect effect classification: %s", action)
		}
	}
}
