package agent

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
	"clara/pkg/core"
	"clara/pkg/model"
)

func TestCloudPlanAfterSynchronousQuestion(t *testing.T) {
	for _, format := range []string{"tagged", "plain"} {
		t.Run(format, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			s := testService(t)
			chat := ordinaryTest(t, s)
			if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
				t.Fatal(err)
			}
			markdown := "# Offline page\n\n" + strings.Repeat("- Draw a frame.\n", 300) + "\nVerify touch controls."
			fixture := &capturedPromptModel{reply: func(_ context.Context, call model.Call, step int) (model.StreamResponse, error) {
				if effort := call.ProviderOptions.ReasoningEffort; effort == nil || *effort != "high" {
					t.Errorf("planning request %d did not use maximum effort: %v", step, effort)
				}
				if step == 1 {
					return residentPartsStream(
						fixtureToolCall("ask", questionToolName, `{"questions":[{"id":"target","text":"Which device?"},{"id":"color","text":"Which color?"}]}`),
						model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
					), nil
				}
				requirePromptText(t, promptLayerText(call, model.MessageRoleDeveloper), "Current mode: plan", "# Swarm", "<proposed_plan>", "</proposed_plan>")
				if result, ok := questionTestResults(call)["ask/c1"].(model.ToolResultOutputContentText); !ok || !strings.Contains(result.Text, `"status":"posted"`) || !strings.Contains(promptLayerText(call, model.MessageRoleUser), `"answer":"Phone"`) {
					t.Errorf("recovered answer = %+v", result)
				}
				if format == "plain" {
					return residentTextStream(markdown), nil
				}
				return residentPartsStream(
					model.StreamPart{Type: model.StreamPartTypeTextStart, ID: "plan"},
					model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "plan", Delta: "<proposed_"},
					model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "plan", Delta: "plan>\n" + markdown + "\n</pro"},
					model.StreamPart{Type: model.StreamPartTypeTextDelta, ID: "plan", Delta: "posed_plan>"},
					model.StreamPart{Type: model.StreamPartTypeTextEnd, ID: "plan"},
					model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonStop},
				), nil
			}}
			s.Model = fixture
			input, err := s.Submit(ctx, "one", chat.ID, SubmitInput{Text: "Plan a page", Selection: &ModelSelection{RuntimeMode: core.Swarm}})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			questions, err := pendingQuestionsForTest(ctx, s.DB.Client, chat.ID)
			if err != nil || len(questions) != 1 {
				t.Fatalf("waiting questions = %v, %v", questions, err)
			}
			s = New(s.DB, s.Blobs, s.Devices, fixture, s.MaxTurns, s.Log)
			options := QuestionAnswerOptions{SkippedIDs: []string{"color"}}
			if err := s.Answer(ctx, "one", chat.ID, input.TurnID, questions[0].ID, map[string]string{"target": "Phone"}, options); err != nil {
				t.Fatal(err)
			}
			next := nextJob(t, s, chat.ID)
			if err := s.run(ctx, next); err != nil {
				t.Fatal(err)
			}
			key := answerMessageKey(next.turn)
			if format == "plain" {
				countTest(t, 0, s.DB.ConversationPlan.Query())
				before, err := workingContext(ctx, s.DB.Client, chat.ID)
				if err != nil {
					t.Fatal(err)
				}
				for range 2 {
					plan, turn, err := s.ControlPlan(ctx, "one", chat.ID, key, "propose")
					if err != nil || plan == nil || plan.ID != key || plan.State != planPending || turn != "" {
						t.Fatalf("manual proposal = %+v, turn = %q, err = %v", plan, turn, err)
					}
				}
				after, err := workingContext(ctx, s.DB.Client, chat.ID)
				if err != nil || !bytes.Equal(before.History, after.History) || !bytes.Equal(before.PromptWindow, after.PromptWindow) {
					t.Fatalf("manual proposal changed model context: %v", err)
				}
				countTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(key), message.BodyEQ(markdown), message.PlanProposalEQ(true)))
			}
			countTest(t, 1, s.DB.Event.Query().Where(event.KindEQ("plan.changed")))
			countTest(t, 2, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID)))
			pending, err := s.DB.ConversationPlan.Get(ctx, key)
			if err != nil || pending.State != planPending || pending.Markdown != markdown || len(fixture.calls) != 2 {
				t.Fatalf("pending plan = %+v, model calls = %d, err = %v", pending, len(fixture.calls), err)
			}
			if _, err := s.ApprovePlan(ctx, "one", chat.ID, key, nil); err != nil {
				t.Fatal(err)
			}
			execution := &capturedPromptModel{}
			s.Model = execution
			if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(execution.calls) == 0 {
				t.Fatal("execution never reached the model")
			}
			if effort := execution.calls[0].ProviderOptions.ReasoningEffort; effort == nil || *effort != "high" {
				t.Errorf("plan execution did not use maximum effort: %v", effort)
			}
			policy := promptLayerText(execution.calls[0], model.MessageRoleDeveloper)
			if strings.Count(policy, "# Swarm") != 1 {
				t.Fatal("approval dropped or repeated the Swarm workflow")
			}
			start := strings.LastIndex(policy, "<collaboration_mode>")
			if start < 0 {
				t.Fatal("approval omitted the mode notice")
			}
			notice, _, _ := strings.Cut(policy[start:], "</collaboration_mode>")
			requirePromptText(t, notice, "Current mode: execute", "Active workflows: swarm", "Swarm delegation is active")
			prompt := promptLayerText(execution.calls[0], model.MessageRoleUser)
			if strings.Count(prompt, markdown) != 1 || strings.Count(prompt, approvalCommand) != 1 {
				t.Fatal("execution did not receive the full approved Markdown exactly once")
			}
			follow := submitTest(t, s, chat.ID, "Change the color", "steer")
			if job := nextJob(t, s, chat.ID); job.turn != follow.TurnID || job.plan || job.planID != "" {
				t.Fatalf("follow-up mode = %+v", job)
			}
		})
	}
}

func TestCloudManualProposalEligibility(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	send := func(text string) string {
		t.Helper()
		input := submitTest(t, s, chat.ID, text, "steer")
		if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
			t.Fatal(err)
		}
		return answerMessageKey(input.TurnID)
	}
	reject := func(key string) {
		t.Helper()
		if _, _, err := s.ControlPlan(ctx, "one", chat.ID, key, "propose"); !errors.Is(err, ErrStalePlan) {
			t.Fatalf("proposing stale reply %q: %v", key, err)
		}
	}
	execution := send("Execution reply")
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	reject(execution)
	earlier := send("First version")
	if err := s.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	reject(earlier)
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	latest := send("Second version")
	reject(earlier)
	if _, _, err := s.ControlPlan(ctx, "one", chat.ID, latest, "propose"); err != nil {
		t.Fatal(err)
	}
	branch, err := s.Branch(ctx, "one", chat.ID, "", latest)
	if err != nil {
		t.Fatal(err)
	}
	countTest(t, 1, s.DB.Message.Query().Where(message.KeyEQ(branchMessageKey(branch.ID, latest)), message.PlanProposalEQ(true)))
	if approved, pending, err := ReadConversationPlans(ctx, s.DB.Client, branch); err != nil || approved != nil || pending != nil {
		t.Fatalf("branch inherited plan state: %+v, %+v, %v", approved, pending, err)
	}
	if _, _, err := s.ControlPlan(ctx, "one", chat.ID, latest, "discard"); err != nil {
		t.Fatal(err)
	}
	reject(latest)
	if _, err := s.ApprovePlan(ctx, "one", chat.ID, latest, nil); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("approved discarded reply: %v", err)
	}
}

func TestApprovalQueuedBeforePlanTracking(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	const markdown = "# Existing proposal"
	key := saveTestProposal(t, s, chat.ID, markdown)
	turn, err := s.ApprovePlan(ctx, "one", chat.ID, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Run.UpdateOneID(turn).SetPlanID("").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.ConversationPlan.DeleteOneID(key).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	inputs, err := pendingRunInputs(ctx, s.DB.Client, nextJob(t, s, chat.ID), "")
	if err != nil || len(inputs) != 1 || inputs[0].Body != approvedPlanInstruction+markdown {
		t.Fatalf("legacy execution input = %+v, %v", inputs, err)
	}
}

func TestRegeneratingReplyDiscardsManualProposal(t *testing.T) {
	ctx := t.Context()
	s := testService(t)
	chat := ordinaryTest(t, s)
	if err := s.SetPlanMode(ctx, "one", chat.ID, true); err != nil {
		t.Fatal(err)
	}
	turn := submitTest(t, s, chat.ID, "Plan the update", "steer").TurnID
	if err := s.run(ctx, nextJob(t, s, chat.ID)); err != nil {
		t.Fatal(err)
	}
	key := answerMessageKey(turn)
	if _, _, err := s.ControlPlan(ctx, "one", chat.ID, key, "propose"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlanMode(ctx, "one", chat.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, "one", chat.ID, turn, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if plan, err := s.DB.ConversationPlan.Get(ctx, key); err != nil || plan.State != planDiscarded {
		t.Fatalf("replaced proposal = %+v, %v", plan, err)
	}
}
