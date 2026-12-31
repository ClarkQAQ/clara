package execution

import (
	"context"
	"errors"
	"fmt"

	ent "clara/ent/cloud"
	"clara/internal/logging"
	"clara/internal/selected/chat/agent/subagent/lifecycle"
	chats "clara/internal/selected/chat/cloud"
	"clara/internal/selected/chat/cloud/checkpoint"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	accounting "clara/internal/selected/chat/cloud/usage"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/pkg/core"
	"clara/pkg/model"
	questiontool "clara/pkg/tool/question"
)

func (s *Service) Run(ctx context.Context, j turnstate.Job) error {
	conversation, err := s.Conversations.Get(ctx, j.Account, j.Conversation)
	if err != nil {
		return err
	}
	j.Project, err = turnstate.ReadProject(ctx, s.DB.Client, j.Account, conversation.GroupID)
	if errors.Is(err, blob.ErrProjectFolderRequired) {
		state, beginErr := s.Begin(ctx, j)
		if beginErr != nil || state == nil {
			return beginErr
		}
		return s.Finish(ctx, j, state, "stopped", host.StoredStatus("project_folder_required", blob.ErrProjectFolderRequired.Error()))
	}
	if err != nil {
		return err
	}
	return s.Execute(ctx, j, s.Stream, nil)
}

func (s *Service) Execute(ctx context.Context, j turnstate.Job, stream func(context.Context, turnstate.Job, *checkpoint.State, model.LanguageModel) error, checkCompletion func(context.Context, turnstate.Job, *checkpoint.State) error) (runErr error) {
	ctx = logging.WithRunID(ctx, j.Turn)
	if j.Tick == nil {
		worker := s.Context.BorrowSummary(j.Conversation)
		j.Background = worker.Work
		defer worker.Release()
	}
	state, err := s.Begin(ctx, j)
	if err != nil {
		return err
	}
	if state == nil {
		return nil
	}
	ctx, releaseActivity := s.Devices.TrackActivity(ctx, j.Account, j.Conversation, j.Turn)
	defer releaseActivity()
	j.ResearchCleanup = lifecycle.NewResearchTaskCleanup(ctx)
	defer func() { j.ResearchCleanup.Finish(ctx, runErr) }()
	j.Temporary, j.TemporaryPersonalization = state.Temporary, state.TemporaryPersonalization
	state.ModelReplayable = new(false)
	if j.Kind == "ordinary" && state.ToolBoundary == nil {
		state.ToolBoundary = new(false)
	}
	if j.Temporary {
		ctx = relay.WithoutRequestBodyLogging(ctx)
	}
	state.DiscardLegacyPrompt()
	if core.RetiredTool(state.Staged, state.Script) != "" {
		return s.stopRetiredTool(ctx, j, state)
	}
	if err := s.Conversations.RecoverQuestions(ctx, j, state); err != nil {
		if errors.Is(err, chats.ErrQuestionPending) {
			s.Log.DebugContext(ctx, "agent run waiting for user input")
			return nil
		}
		return err
	}
	if err := s.recoverCommittedEffects(ctx, s.DB.Client, j, state); err != nil {
		return err
	}
	start, usage := len(state.History), state.StagedQuestionUsage
	if detail := state.RecoverPendingInterruption(); detail != "" {
		return s.Finish(ctx, j, state, "interrupted", detail)
	}
	if batch := questiontool.Collect(state.History[start:]); batch != nil {
		if batch.Sync {
			state.PauseForQuestions(batch)
		}
		if err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.DB.LockAccount(ctx, tx, j.Account); err != nil {
				return err
			}
			if err := checkpoint.WriteCheckpoint(ctx, s.DB, tx, j, state); err != nil {
				return err
			}
			if usage != nil {
				if err := accounting.RecordUsage(ctx, tx, j.Account, *usage); err != nil {
					return err
				}
			}
			if !batch.Sync {
				return chats.PostQuestions(ctx, s.DB, tx, j, batch)
			}
			return nil
		}); err != nil {
			return err
		}
	} else if err := s.Checkpoint.Save(ctx, j, state); err != nil {
		return err
	}
	trackTyping := s.ChannelTyping
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if state.Complete {
			if checkCompletion != nil {
				if err := checkCompletion(ctx, j, state); err != nil {
					if errors.Is(err, chats.ErrMessageNotSent) {
						return s.Finish(ctx, j, state, "failed", host.StoredStatus("resident_reply_not_sent", chats.ErrMessageNotSent.Error()))
					}
					return err
				}
				if !state.Complete {
					if err := s.Checkpoint.Save(ctx, j, state); err != nil {
						return err
					}
					continue
				}
			}
			if j.PlanID != "" && state.PlanOutcome == "" && state.Questions == nil {
				if err := s.Conversations.ContinueTrackedPlan(ctx, j, state); err != nil {
					return err
				}
				continue
			}
			finished, err := s.Complete(ctx, j, state)
			if err != nil || finished {
				return err
			}
			continue
		}
		if _, err := s.Receive(ctx, j, state); err != nil {
			return err
		}
		language, modelErr := s.LanguageModel(ctx, j.Account, j.ModelAlias, j.Effort)
		if language == nil || modelErr != nil {
			state.ModelReplayable = new(true)
			s.Log.WarnContext(ctx, "agent model unavailable", "error_type", fmt.Sprintf("%T", modelErr))
			failure := relay.Failure{Code: "model_not_configured", Message: "No model is configured."}
			switch {
			case errors.Is(modelErr, relay.ErrModel):
				failure = relay.Failure{Code: "model_unavailable", Message: relay.ErrModel.Error()}
			case modelErr != nil:
				failure = relay.DiagnoseFailure(modelErr)
				if failure.Code == "" {
					failure = relay.Failure{Code: "model_setup_failed", Message: "The service could not initialize the selected model."}
				}
			}
			return s.Finish(ctx, j, state, "failed", host.FormatRunFailure(j.Turn, failure))
		}
		if trackTyping != nil && j.Kind == "clara" {
			typingCtx, cancelTyping := context.WithCancel(ctx)
			done := make(chan struct{})
			go func(track func(context.Context, string, string)) {
				defer close(done)
				track(typingCtx, j.Account, j.Turn)
			}(trackTyping)
			defer func() {
				cancelTyping()
				<-done
			}()
			trackTyping = nil
		}
		if err := stream(ctx, j, state, language); err != nil {
			if errors.Is(err, errSleeping) {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := s.Tools.Extra.RecoverEffects(ctx, s.DB.Client, j, state); err != nil {
				return err
			}
			unknown := state.RecoverPending()
			if state.DeviceUnknown {
				return s.Finish(ctx, j, state, "interrupted", checkpoint.DesktopUnknownStatus())
			}
			if unknown || errors.Is(err, core.ErrScriptInterrupted) {
				return s.Finish(ctx, j, state, "interrupted", host.StoredStatus("execution_interrupted", "The outcome of an operation is unknown. Verify it before sending a new message."))
			}
			if errors.Is(err, host.ErrPersonalAgent) {
				return s.Finish(ctx, j, state, "stopped", host.StoredStatus("personal_agent_unavailable", err.Error()))
			}
			s.Log.WarnContext(ctx, "agent model or checkpoint failed", "error_type", fmt.Sprintf("%T", err))
			return s.Finish(ctx, j, state, "failed", host.RunFailureDetail(j.Turn, err))
		}
		state.Complete = true
		if err := s.Checkpoint.Save(ctx, j, state); err != nil {
			return err
		}
	}
}
