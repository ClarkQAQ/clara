package conversation_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	ent "clara/ent/cloud"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/internal/config"
	"clara/internal/selected/agent/cloud"
	"clara/internal/selected/agent/cloud/agenttest"
	"clara/internal/selected/agent/cloud/demo"
	chats "clara/internal/selected/chat/cloud"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/model"
)

func TestEditCompletedOrdinaryTurn(t *testing.T) {
	for _, tc := range []struct {
		name string
		tool bool
	}{
		{name: "before tools"},
		{name: "after a file write", tool: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s := agenttest.New(t)
			chat := agenttest.OrdinaryTest(t, s)
			const original, edited, answer = "Original instruction", "Edited instruction", "Original answer"
			first := agenttest.SubmitTest(t, s, chat.ID, original, "steer")
			fixture := &agenttest.CapturedPromptModel{Reply: func(_ context.Context, _ model.Call, step int) (model.StreamResponse, error) {
				if tc.tool && step == 1 {
					return agenttest.ResidentPartsStream(
						model.StreamPart{Type: model.StreamPartTypeToolCall, ID: "edit-original-action", ToolCallName: "write",
							ToolCallInput: `{"path":"edited-once.txt","content":"once"}`},
						model.StreamPart{Type: model.StreamPartTypeFinish, FinishReason: model.FinishReasonToolCalls},
					), nil
				}
				return agenttest.ResidentTextStream(answer), nil
			}}
			s.Model = fixture
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			target := readTurnEditTarget(t, s, chat)
			if target == nil || target.MessageID != first.MessageID || target.TurnID != first.TurnID || target.Draft != original || target.Correction != tc.tool {
				t.Fatalf("edit target = %+v", target)
			}
			replacement, err := s.Conversations.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, &chats.TurnInputEdit{
				MessageID: first.MessageID, Text: edited, RequestID: "edit-completed",
			})
			if err != nil || replacement == "" || replacement == first.TurnID {
				t.Fatalf("edit = %q, %v", replacement, err)
			}
			second := &agenttest.CapturedPromptModel{}
			s.Model = second
			if err := s.Execution.Run(ctx, agenttest.NextJob(t, s, chat.ID)); err != nil {
				t.Fatal(err)
			}
			if len(second.Calls) != 1 {
				t.Fatalf("edited turn issued %d model calls", len(second.Calls))
			}
			call := second.Calls[0]
			userLayer := agenttest.PromptLayerText(call, model.MessageRoleUser)
			if strings.Count(userLayer, edited) != 1 || strings.Contains(userLayer, original) != tc.tool {
				t.Fatalf("model user context = %q", userLayer)
			}
			old, err := s.DB.Message.Query().Where(message.KeyEQ(first.MessageID)).Only(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.tool {
				if old.Body != edited || old.TurnID != replacement {
					t.Fatalf("replacement did not preserve the original input ID: %v", old)
				}
				if _, err := s.DB.Run.Get(ctx, first.TurnID); !ent.IsNotFound(err) {
					t.Fatalf("old turn was not replaced: %v", err)
				}
				return
			}
			if old.Body != original || old.TurnID != first.TurnID {
				t.Fatalf("correction replaced executed input: %v", old)
			}
			correction, err := s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.TurnIDEQ(replacement), message.RoleEQ("user")).Only(ctx)
			if err != nil || correction.Key == first.MessageID || correction.ReplyTo != first.MessageID || correction.Body != edited {
				t.Fatalf("correction message = %v, %v", correction, err)
			}
			existing, err := s.DB.Message.Query().Where(message.KeyEQ(chatlog.AnswerMessageKey(first.TurnID))).Only(ctx)
			if err != nil || existing.Body != answer {
				t.Fatalf("correction replaced recorded output: %v, %v", existing, err)
			}
			calls, ids, _ := agenttest.RecoveredToolExchange(t, call.Prompt)
			if !slices.Equal(calls, []string{"edit-original-action"}) || !slices.Equal(calls, ids) {
				t.Fatalf("saved tool history = %v / %v", calls, ids)
			}
			body, err := s.Blobs.Read(ctx, "one", "/edited-once.txt")
			if err != nil || string(body) != "once" {
				t.Fatalf("earlier tool replayed: %q, %v", body, err)
			}
		})
	}
}

func TestPendingOrdinaryEditSurvivesRestart(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	s := agenttest.TestServiceAt(t, dataDir)
	chat := agenttest.OrdinaryTest(t, s)
	first := agenttest.SubmitTest(t, s, chat.ID, "Original request", "steer")
	job := agenttest.NextJob(t, s, chat.ID)
	agenttest.StartedContinueFixture(t, s, job)
	active, cancel, ok := s.Scheduler.Acquire(ctx, job.Identity)
	if !ok {
		t.Fatal("could not acquire first worker")
	}
	defer cancel()
	target := readTurnEditTarget(t, s, chat)
	if target == nil || target.MessageID != first.MessageID || target.Correction {
		t.Fatalf("running input edit target = %+v", target)
	}
	if err := active.Err(); err != nil {
		t.Fatalf("reading editor eligibility stopped the active run: %v", err)
	}
	edit := &chats.TurnInputEdit{MessageID: first.MessageID, Text: "Saved edit", RequestID: "persisted-edit"}
	if turn, err := s.Conversations.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, edit); err != nil || turn != "" {
		t.Fatalf("running edit was not deferred: %q, %v", turn, err)
	}
	agenttest.WaitStoppingCancellation(t, active)
	if target := readTurnEditTarget(t, s, chat); target != nil {
		t.Fatalf("accepted edit left the old editor available: %+v", target)
	}
	if turn, err := s.Conversations.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, edit); err != nil || turn != "" {
		t.Fatalf("idempotent edit receipt while stopping = %q, %v", turn, err)
	}
	other := &chats.TurnInputEdit{MessageID: first.MessageID, Text: "Conflicting edit", RequestID: "different-request"}
	if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, other); !errors.Is(err, chats.ErrStaleRetry) {
		t.Fatalf("competing edit accepted while stop was in flight: %v", err)
	}
	before, err := s.DB.Message.Query().Where(message.KeyEQ(first.MessageID)).Only(ctx)
	if err != nil || before.Body != "Original request" || before.TurnID != first.TurnID {
		t.Fatalf("pending edit modified input before settlement: %v, %v", before, err)
	}
	db, err := store.Open(ctx, store.Config{DataRoot: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files, err := blob.New(ctx, db, config.Env{DataRoot: dataDir, BlobBackend: "localfs", MaxFileBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	recovered := agent.New(db, files, nil, demo.Fixture{}, 2, s.Log)
	if err := recovered.Scheduler.RecoverStoppingTurns(ctx); err != nil {
		t.Fatal(err)
	}
	if err := recovered.Conversations.ApplyPendingTurnEdits(ctx); err != nil {
		t.Fatal(err)
	}
	next := agenttest.NextJob(t, recovered, chat.ID)
	if next.Turn == first.TurnID {
		t.Fatal("restored pending edit reused a stopped run")
	}
	if turn, err := recovered.Conversations.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, edit); err != nil || turn != next.Turn {
		t.Fatalf("idempotent edit receipt after restart = %q, %v, want %s", turn, err, next.Turn)
	}
	if err := recovered.Execution.Run(ctx, next); err != nil {
		t.Fatal(err)
	}
	if got := agenttest.Transcript(t, recovered, chat.ID); !slices.Equal(got, []string{"user:Saved edit", "assistant:Demo reply: Saved edit"}) {
		t.Fatalf("recovered edit produced %v", got)
	}
}

func TestPendingOrdinaryEditWaitsForUnknownToolConfirmation(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	first := agenttest.SubmitTest(t, s, chat.ID, "Start the file operation", "steer")
	job := agenttest.NextJob(t, s, chat.ID)
	state := agenttest.StartedContinueFixture(t, s, job)
	target := readTurnEditTarget(t, s, chat)
	if target == nil || target.Correction {
		t.Fatalf("initial editor target = %+v", target)
	}
	state.ToolBoundary = new(true)
	state.Staged = []model.Message{{Role: model.MessageRoleAssistant, Content: []model.MessagePart{
		model.ToolCallPart{ToolCallID: "may-have-run", ToolName: "exec_command", Input: `{"cmd":"printf once >> checked.txt"}`},
	}}}
	state.Effects = map[string]bool{"may-have-run": true}
	if err := s.Checkpoint.Save(ctx, job, state); err != nil {
		t.Fatal(err)
	}
	active, cancel, ok := s.Scheduler.Acquire(ctx, job.Identity)
	if !ok {
		t.Fatal("could not acquire current run")
	}
	t.Cleanup(cancel)
	edit := &chats.TurnInputEdit{MessageID: target.MessageID, Text: "Use a different destination", RequestID: "unknown-effect-edit"}
	if turn, err := s.Conversations.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, edit); err != nil || turn != "" {
		t.Fatalf("editing while a tool was running = %q, %v", turn, err)
	}
	agenttest.WaitStoppingCancellation(t, active)
	s.Scheduler.Release(job.Identity, cancel)
	current, err := s.DB.Run.Get(ctx, first.TurnID)
	if err != nil || current.State != run.StateInterrupted || current.Acknowledged {
		t.Fatalf("unknown tool settled as %v, %v", current, err)
	}
	if err := s.Conversations.ApplyPendingTurnEdits(ctx); err != nil {
		t.Fatal(err)
	}
	agenttest.CountTest(t, 1, s.DB.Run.Query().Where(run.ConversationIDEQ(chat.ID)))
	if err := s.Conversations.ConfirmInterrupted(ctx, "one", chat.ID, first.TurnID); err != nil {
		t.Fatal(err)
	}
	if err := s.Conversations.ApplyPendingTurnEdits(ctx); err != nil {
		t.Fatal(err)
	}
	replacement := agenttest.NextJob(t, s, chat.ID)
	if replacement.Turn == first.TurnID {
		t.Fatal("pending edit resumed without carrying the correction as new input")
	}
	fixture := &agenttest.CapturedPromptModel{}
	s.Model = fixture
	if err := s.Execution.Run(ctx, replacement); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Calls) != 1 {
		t.Fatalf("correction delivered %d model calls", len(fixture.Calls))
	}
	_, _, results := agenttest.RecoveredToolExchange(t, fixture.Calls[0].Prompt)
	if !strings.Contains(results["may-have-run"], "unknown") {
		t.Fatalf("model did not receive the unknown outcome: %v", results)
	}
	correction, err := s.DB.Message.Query().Where(message.ConversationIDEQ(chat.ID), message.TurnIDEQ(replacement.Turn), message.RoleEQ("user")).Only(ctx)
	if err != nil || correction.ReplyTo != first.MessageID || correction.Body != edit.Text {
		t.Fatalf("automatically queued correction = %v, %v", correction, err)
	}
	if _, err := s.Blobs.Read(ctx, "one", "/checked.txt"); err == nil {
		t.Fatal("corrected run repeated the unknown tool call")
	}
}

func TestActiveOrdinaryEditRevokedByNewSubmission(t *testing.T) {
	ctx := t.Context()
	s := agenttest.New(t)
	chat := agenttest.OrdinaryTest(t, s)
	first := agenttest.SubmitTest(t, s, chat.ID, "Original request", "steer")
	job := agenttest.NextJob(t, s, chat.ID)
	agenttest.StartedContinueFixture(t, s, job)
	active, cancel, ok := s.Scheduler.Acquire(ctx, job.Identity)
	if !ok {
		t.Fatal("could not acquire current run")
	}
	defer s.Scheduler.Release(job.Identity, cancel)
	if readTurnEditTarget(t, s, chat) == nil {
		t.Fatal("original active edit target was unavailable")
	}
	later := agenttest.SubmitTest(t, s, chat.ID, "Later request", "queue")
	if readTurnEditTarget(t, s, chat) != nil {
		t.Fatal("later queued request left the active edit target available")
	}
	if _, err := s.Conversations.Regenerate(ctx, "one", chat.ID, first.TurnID, "", nil, &chats.TurnInputEdit{
		MessageID: first.MessageID, Text: "Stale edit", RequestID: "stale-active-edit",
	}); !errors.Is(err, chats.ErrStaleRetry) {
		t.Fatalf("stale edit returned %v", err)
	}
	if err := active.Err(); err != nil {
		t.Fatalf("rejected edit canceled active run: %v", err)
	}
	if queued := agenttest.QueueTest(t, s, chat.ID); len(queued.Messages) != 1 || queued.Messages[0].ID != later.MessageID {
		t.Fatalf("stale edit touched the later message: %+v", queued)
	}
}

func readTurnEditTarget(t *testing.T, s *agent.Service, chat *ent.Conversation) *chats.EditableTurnInput {
	t.Helper()
	var target *chats.EditableTurnInput
	if err := s.DB.Read(t.Context(), func(tx *ent.Tx) error {
		selected, err := tx.Conversation.Get(t.Context(), chat.ID)
		if err != nil {
			return err
		}
		_, _, target, err = chats.RetryTarget(t.Context(), tx, selected)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return target
}
