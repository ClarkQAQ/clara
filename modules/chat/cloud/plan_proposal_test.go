package conversation_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"clara/ent/cloud/event"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/execution"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/composer"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/core"
	"clara/pkg/model"
)

func TestCloudPlanAfterSynchronousQuestion(t *testing.T) {
	for _, format := range []string{"tagged", "plain"} {
		t.Run(format, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			s := agenttest.New(t)
			chat := agenttest.OrdinaryTest(t, s)
			if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
				t.Fatal(err)
			}
			markdown := "# Offline page\n\n" + strings.Repeat("- Draw a frame.\n", 300) + "\nVerify touch controls."
			fixture := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if effort := call.ProviderOptions.ReasoningEffort; effort == nil || *effort != "high" {
					t.Errorf("planning request %d did not use maximum effort: %v", step, effort)
				}
				if step == 1 {
					return agenttest.ResidentPartsStream(
						agenttest.FixtureToolCall("ask", chats.QuestionToolName, `{"questions":[{"id":"target","text":"Which device?"},{"id":"color","text":"Which color?"}]}`),
						model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
					), nil
				}
				agenttest.RequirePromptText(t, agenttest.PromptLayerText(call, model.MessageRoleDeveloper), "Current mode: plan", "# Swarm", "<proposed_plan>", "</proposed_plan>")
				if result, ok := agenttest.QuestionTestResults(call)["ask/c1"].(model.ToolResultOutputContentText); !ok || !strings.Contains(result.Text, `"status":"posted"`) || !strings.Contains(agenttest.PromptLayerText(call, model.MessageRoleUser), `"answer":"Phone"`) {
					t.Errorf("recovered answer = %+v", result)
				}
				if format == "plain" {
					return agenttest.ResidentTextStream(markdown), nil
				}
				return agenttest.ResidentPartsStream(
					model.StreamPart{Type: model.StreamPartTypeTextStart, ID: "plan"},
					model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "plan", Delta: "<proposed_"},
					model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "plan", Delta: "plan>\n" + markdown + "\n</pro"},
					model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "plan", Delta: "posed_plan>"},
					model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: "plan"},
					model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop},
				), nil
			}}
			s.Model = fixture
			input, err := s.Conversations.Submit(ctx, "one", chat.ID, chats.SubmitInput{Text: "Plan a page", Selection: &composer.ModelSelection{RuntimeMode: core.Swarm}})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			questions, err := agenttest.PendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
			if err != nil || len(questions) != 1 {
				t.Fatalf("waiting questions = %v, %v", questions, err)
			}
			s = agent.New(s.DB, s.Blobs, s.Devices, fixture, s.MaxTurns, s.Log)
			options := chats.QuestionAnswerOptions{SkippedIDs: []string{"color"}}
			if err := s.Conversations.Answer(ctx, "one", chat.ID, input.TurnID, questions[0].ID, map[string]string{"target": "Phone"}, options); err != nil {
				t.Fatal(err)
			}
			next := agenttest.NextJob(t, s, chat.ID)
			if err := s.Execution.Run(ctx, next); err != nil {
				t.Fatal(err)
			}
			key := chatlog.AnswerMessageKey(next.Turn)
			if format == "plain" {
				agenttest.CountTest(t, 0, s.DB.ConversationPlan.Query())
				before, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
				if err != nil {
					t.Fatal(err)
				}
				for range 2 {
					plan, turn, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, key, "propose")
					if err != nil || plan == nil || plan.ID != key || plan.State != checkpoint.PlanPending || turn != "" {
						t.Fatalf("manual proposal = %+v, turn = %q, err = %v", plan, turn, err)
					}
				}
				after, err := chatlog.WorkingContext(ctx, s.DB.Client, chat.ID)
				if err != nil || !bytes.Equal(before.History, after.History) || !bytes.Equal(before.PromptWindow, after.PromptWindow) {
					t.Fatalf("manual proposal changed model context: %v", err)
				}
				agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(key), message.BodyEQ(markdown), message.PlanProposalEQ(true)))
			}
			agenttest.CountTest(t, 1, s.DB.Event.Query().Where(event.KindEQ("plan.changed")))
			agenttest.CountTest(t, 2, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID)))
			pending, err := s.DB.ConversationPlan.Get(ctx, key)
			if err != nil || pending.State != checkpoint.PlanPending || pending.Markdown != markdown || len(fixture.Calls) != 2 {
				t.Fatalf("pending plan = %+v, model calls = %d, err = %v", pending, len(fixture.Calls), err)
			}
			if _, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, key, nil); err != nil {
				t.Fatal(err)
			}
			execution := &agenttest.CapturedPromptModel{}
			s.Model = execution
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(execution.Calls) == 0 {
				t.Fatal("execution never reached the model")
			}
			if effort := execution.Calls[0].ProviderOptions.ReasoningEffort; effort == nil || *effort != "high" {
				t.Errorf("plan execution did not use maximum effort: %v", effort)
			}
			policy := agenttest.PromptLayerText(execution.Calls[0], model.MessageRoleDeveloper)
			if strings.Count(policy, "# Swarm") != 1 {
				t.Fatal("approval dropped or repeated the Swarm workflow")
			}
			start := strings.LastIndex(policy, "<collaboration_mode>")
			if start < 0 {
				t.Fatal("approval omitted the mode notice")
			}
			notice, _, _ := strings.Cut(policy[start:], "</collaboration_mode>")
			agenttest.RequirePromptText(t, notice, "Current mode: execute", "Active workflows: swarm", "Swarm delegation is active")
			prompt := agenttest.PromptLayerText(execution.Calls[0], model.MessageRoleUser)
			if strings.Count(prompt, markdown) != 1 || strings.Count(prompt, chatlog.ApprovalCommand) != 1 {
				t.Fatal("execution did not receive the full approved Markdown exactly once")
			}
			follow := agenttest.SubmitTest(t, s, chat.ID, "Change the color", "steer")
			if job := agenttest.NextJob(t, s, chat.ID); job.Turn != follow.TurnID || job.Plan || job.PlanID != "" {
				t.Fatalf("follow-up mode = %+v", job)
			}
		})
	}
}

func TestCloudManualProposalEligibility(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	send := func(text string) string {
		t.Helper()
		input := agenttest.SubmitTest(t, s, chat.ID, text, "steer")
		if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		return chatlog.AnswerMessageKey(input.TurnID)
	}
	reject := func(key string) {
		t.Helper()
		if _, _, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, key, "propose"); !errors.Is(err, host.ErrStalePlan) {
			t.Fatalf("proposing stale reply %q: %v", key, err)
		}
	}
	execution := send("Execution reply")
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	reject(execution)
	earlier := send("First version")
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	reject(earlier)
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	latest := send("Second version")
	reject(earlier)
	if _, _, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, latest, "propose"); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Conversations.Branch(ctx, "one", chat.ID, "", latest)
	if err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(chatlog.BranchMessageKey(branch.ID, latest)), message.PlanProposalEQ(true)))
	if approved, pending, err := chats.ReadPlans(ctx, s.DB.Client, branch); err != nil || approved != nil || pending != nil {
		t.Fatalf("branch inherited plan state: %+v, %+v, %v", approved, pending, err)
	}
	if _, _, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, latest, "discard"); err != nil {
		t.Fatal(err)
	}
	reject(latest)
	if _, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, latest, nil); !errors.Is(err, host.ErrStalePlan) {
		t.Fatalf("approved discarded reply: %v", err)
	}
}

func TestApprovalQueuedBeforePlanTracking(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	const markdown = "# Existing proposal"
	key := agenttest.SaveTestProposal(t, s, chat.ID, markdown)
	turn, err := s.Conversations.ApprovePlan(ctx, "one", chat.ID, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Run.UpdateOneID(turn).SetPlanID("").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.ConversationPlan.DeleteOneID(key).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	inputs, err := execution.PendingRunInputs(ctx, s.DB.Client, agenttest.NextJob(t, s, chat.ID), "")
	if err != nil || len(inputs) != 1 || inputs[0].Body != chatlog.ApprovedPlanInstruction+markdown {
		t.Fatalf("legacy execution input = %+v, %v", inputs, err)
	}
}

func TestRegeneratingReplyDiscardsManualProposal(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	turn := agenttest.SubmitTest(t, s, chat.ID, "Plan the update", "steer").TurnID
	if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	key := chatlog.AnswerMessageKey(turn)
	if _, _, err := s.Conversations.ControlPlan(ctx, "one", chat.ID, key, "propose"); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, turn, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if plan, err := s.DB.ConversationPlan.Get(ctx, key); err != nil || plan.State != checkpoint.PlanDiscarded {
		t.Fatalf("replaced proposal = %+v, %v", plan, err)
	}
}
