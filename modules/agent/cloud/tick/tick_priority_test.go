package tick_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"clara/ent/cloud/message"
	"clara/ent/cloud/residentagent"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/execution"
	heartbeat "clara/internal/selected/agent/cloud/tick"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/subscriptions"
	turnstate "clara/internal/selected/chat/cloud/turn"
	ticktools "clara/internal/selected/personal-agent/agent"
	"clara/internal/testutil"
	"clara/pkg/model"
)

func TestAgentTickYieldsBeforeEffects(t *testing.T) {
	for _, source := range []string{"steer", "channel", "queue", "paused", "after_send"} {
		t.Run(source, func(t *testing.T) {
			s, chat, _ := agenttest.TestAgentTickOwner(t)
			ctx := t.Context()
			follow, err := s.Subscriptions.PutSubscription(ctx, "one", subscriptions.TickSubscription{Target: "release"})
			if err != nil {
				t.Fatal(err)
			}
			claim := agenttest.RequireTickClaim(t, s, "tick-input", host.Now())
			language := &agenttest.CapturedPromptModel{Reply: func(ctx context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				if step == 1 && source == "after_send" {
					return agenttest.WebFixtureCall("clara__message__send", `{"channel":"web","text":"sent"}`), nil
				}
				if step == 1 || source == "after_send" && step == 2 {
					switch source {
					case "channel":
						if _, err := s.Conversations.Send(ctx, "one", chat.ID, "input", "", "channel-1", "channel"); err != nil {
							t.Fatal(err)
						}
					case "queue":
						agenttest.SubmitTest(t, s, chat.ID, "input", "queue")
					default:
						agenttest.SubmitTest(t, s, chat.ID, "input", "steer")
						if source == "paused" {
							if err := s.DB.Conversation.UpdateOneID(chat.ID).SetQueuePaused(true).Exec(ctx); err != nil {
								t.Fatal(err)
							}
						}
					}
					if source == "after_send" {
						return agenttest.WebFixtureCall(ticktools.ReportTickToolName, `{"summary":"already sent"}`), nil
					}
					return agenttest.WebFixtureCall("clara__message__send", `{"channel":"web","text":"sent"}`), nil
				}
				return agenttest.ResidentTextStream(""), nil
			}}
			s.Model = language
			s.Ticks.ExecuteAgentTick(ctx, ctx, claim)
			status, err := s.Subscriptions.List(ctx, "one", 0)
			if err != nil || len(status.Runs) != 1 {
				t.Fatalf("status %+v, %v", status, err)
			}
			messages := s.DB.Message.Query().Where(message.TurnIDEQ(claim.Input.ID), message.RoleEQ("assistant"))
			if source != "steer" && source != "channel" {
				if status.Runs[0].Reason != "organization_completed" {
					t.Fatalf("unexpected yield %+v", status)
				}
				agenttest.CountTest(t, 1, messages)
				return
			}
			if status.Runs[0].Reason != "foreground_input" || len(language.Calls) != 1 {
				t.Fatalf("late yield %d calls, %+v", len(language.Calls), status)
			}
			agenttest.CountTest(t, 0, messages)
			row, err := s.DB.AgentTickSubscription.Get(ctx, follow.ID)
			if err != nil || !row.Requested {
				t.Fatalf("lost follow %+v, %v", row, err)
			}
			if err := s.Conversations.PromoteQueues(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.Conversations.PromoteEvents(ctx); err != nil {
				t.Fatal(err)
			}
			inputs, err := execution.PendingRunInputs(ctx, s.DB.Client, agenttest.NextJob(t, s, chat.ID), "")
			if err != nil || len(inputs) != 1 || inputs[0].Body != "input" {
				t.Fatalf("lost foreground input %+v, %v", inputs, err)
			}
		})
	}
}

func TestAgentTickConditionalExtraCheck(t *testing.T) {
	testAgentTickDatabases(t, checkAgentTickConditionalExtraCheck)
}

func checkAgentTickConditionalExtraCheck(t *testing.T, s *agent.Service) {
	ctx := t.Context()
	chat, err := s.Conversations.Ensure(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	at := host.Now()
	if err := s.Ticks.InitializeAgentTickSchedules(ctx, at); err != nil {
		t.Fatal(err)
	}
	interval := s.Limits().TickInterval.Milliseconds()
	at += interval
	report := turnstate.TickResidentResult{TickOrganizationReport: turnstate.TickOrganizationReport{NextAfter: time.Minute, OnlyIfNewMessages: true}}
	first := agenttest.RequireTickClaim(t, s, "regular", at)
	if err := s.Ticks.FinishAgentTick(ctx, first, report, nil, at); err != nil {
		t.Fatal(err)
	}
	if claim, err := s.Ticks.ClaimAgentTick(ctx, "one", "extra", at+time.Minute.Milliseconds()); err != nil || claim != nil {
		t.Fatalf("expected no model call %+v, %v", claim, err)
	}
	requireTickStatus(t, s, at+interval, "discarded", "no_new_messages")
	at += interval
	second := agenttest.RequireTickClaim(t, s, "regular2", at)
	if err := s.DB.Message.Create().SetKey("new-input").SetConversationID(chat.ID).SetTurnID("").SetRole("channel").SetBody("arrived during check").SetCreatedAt(at).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Ticks.FinishAgentTick(ctx, second, report, nil, at); err != nil {
		t.Fatal(err)
	}
	third := agenttest.RequireTickClaim(t, s, "changed", at+time.Minute.Milliseconds())
	if third.InputSequence <= second.InputSequence {
		t.Fatalf("claim did not see input %d", third.InputSequence)
	}
	if err := s.Ticks.InterruptAgentTick(ctx, third, at+time.Minute.Milliseconds()+1); err != nil {
		t.Fatal(err)
	}
	requireTickStatus(t, s, at+interval, "interrupted", "server_restarted")
	agent, err := s.DB.ResidentAgent.Get(ctx, third.AgentID)
	if err != nil || agent.TickLocalSequence != second.InputSequence {
		t.Fatalf("restart consumed input %+v, %v", agent, err)
	}
	at += interval
	fourth := agenttest.RequireTickClaim(t, s, "restart", at)
	if err := s.Ticks.FinishAgentTick(ctx, fourth, report, nil, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Subscriptions.PutSubscription(ctx, "one", subscriptions.TickSubscription{Target: "external news"}); err != nil {
		t.Fatal(err)
	}
	if claim := agenttest.RequireTickClaim(t, s, "follow", at+1); len(claim.Input.PendingFollows) != 1 {
		t.Fatal("conditional check hid external follow")
	}
}

func TestAgentTickDispatchSkipsBusyFirstPage(t *testing.T) {
	s, ready, _ := agenttest.TestAgentTickOwner(t)
	ctx := t.Context()
	at := host.Now()
	s.MaxTurns = heartbeat.TickDispatchBatch + 1
	for i := range heartbeat.TickDispatchBatch {
		account := fmt.Sprintf("busy%d", i)
		if err := testutil.Account(ctx, s.DB, account, account+"@example.test"); err != nil {
			t.Fatal(err)
		}
		chat, err := s.Conversations.Ensure(ctx, account)
		if err != nil {
			t.Fatal(err)
		}
		job := turnstate.Job{Identity: turnstate.Identity{Account: account, Conversation: chat.ID, Turn: account}}
		_, cancel, ok := s.Scheduler.Acquire(ctx, job.Identity)
		if !ok {
			t.Fatal("failed to occupy scheduled conversation")
		}
		defer s.Scheduler.Release(job.Identity, cancel)
	}
	s.DB.ResidentAgent.Update().SetTickNextAt(at - 1).ExecX(ctx)
	s.DB.ResidentAgent.Update().Where(residentagent.ConversationIDEQ(ready.ID)).SetTickNextAt(at).ExecX(ctx)
	var workers sync.WaitGroup
	if err := s.Ticks.DispatchAgentTicks(ctx, at, &workers); err != nil {
		t.Fatal(err)
	}
	workers.Wait()
	status, err := s.Subscriptions.List(ctx, "one", 0)
	if err != nil || len(status.Runs) != 1 || status.Running {
		t.Fatalf("runnable account starved: %+v %v", status, err)
	}
}

func TestTickSessionReadsAreReadOnly(t *testing.T) {
	for _, op := range []string{"list", "config", "answer", "queue", "send"} {
		call := model.ToolCall{Name: "clara__session__" + op, Input: "{}"}
		if execution.TickToolMayNeedRecovery(call) != (op == "send") {
			t.Fatalf("incorrect effect classification: %s", op)
		}
	}
}
