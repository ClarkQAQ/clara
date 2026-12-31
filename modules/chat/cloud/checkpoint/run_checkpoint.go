package checkpoint

import (
	"context"
	"encoding/json"
	"errors"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/run"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/redaction"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/devices/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	questiontool "clara/pkg/tool/question"
	runtool "clara/pkg/tool/run"
)

type State struct {
	Suggestion               *core.SuggestionSource  `json:"-"`
	MCPBindings              map[string]string       `json:",omitempty"`
	Script                   json.RawMessage         `json:",omitempty"`
	DevicePin                *device.DesktopIdentity `json:",omitempty"`
	DeviceUnknown            bool                    `json:",omitempty"`
	Questions                *questiontool.Batch     `json:",omitempty"`
	StagedQuestionUsage      *model.Usage            `json:",omitempty"`
	Runtime                  *runtool.State          `json:",omitempty"`
	PromptWindow             json.RawMessage         `json:"-"`
	Temporary                bool                    `json:",omitempty"`
	TemporaryPersonalization *bool                   `json:",omitempty"`
	PrivateImage             bool                    `json:"Knowledge,omitempty"` // Keep the stored flag for private images on resume.
	PendingMemory            []MemoryChange          `json:",omitempty"`
	PendingContext           []prompt.InputSnapshot  `json:",omitempty"`
	PendingInputs            int                     `json:",omitempty"` // Unsent messages at the end of History.
	Rewrite                  *Rewrite                `json:",omitempty"`
	ContextVersion           int64
	StagedFinal              bool
	History                  []model.Message
	Staged                   []model.Message
	Results                  map[string]model.Message
	Effects                  map[string]bool
	ReadCalls                map[string]bool
	Final                    string
	Complete                 bool
	PlanOutcome              string `json:",omitempty"`
	PlanSummary              string `json:",omitempty"`
	ReviewReminder           string `json:",omitempty"`
	ReplyReminderFor         int64  `json:",omitempty"`
	ReplyAcceptedFor         *int64 `json:",omitempty"`
	StagedReplyInputID       int64  `json:",omitempty"`
	ModelReplayable          *bool  `json:",omitempty"`
	ToolBoundary             *bool  `json:",omitempty"` // Nil in checkpoints written before tool boundaries were tracked.
	RecoveryBlocked          bool   `json:",omitempty"`
	ContinuationSequence     int64  `json:",omitempty"`
}

func (state *State) AppendPendingInputs(messages ...model.Message) {
	state.History = append(state.History, messages...)
	state.PendingInputs += len(messages)
}

func ReadRunCheckpoint(ctx context.Context, client *ent.Client, owner string, raw []byte) (*State, error) {
	working, err := chatlog.WorkingContext(ctx, client, owner)
	if err != nil {
		return nil, err
	}
	state := &State{}
	if len(raw) > 0 {
		err = json.Unmarshal(raw, state)
	} else {
		err = json.Unmarshal(working.History, &state.History)
	}
	if err != nil {
		return nil, err
	}
	state.History = PairedProviderTools(state.History)
	state.ContextVersion, state.PromptWindow = working.Version, working.PromptWindow
	return state, nil
}

func marshalCheckpoint(state *State) (State, []byte, error) {
	persisted := *state
	persisted.ContextVersion++
	persisted.History = redaction.RedactImageCalls(state.History)
	persisted.Staged = redaction.RedactImageCalls(state.Staged)
	if state.Rewrite != nil {
		rewrite := *state.Rewrite
		rewrite.History = redaction.RedactImageCalls(rewrite.History)
		persisted.Rewrite = &rewrite
	}
	raw, err := json.Marshal(&persisted)
	return persisted, raw, err
}

func WriteCheckpoint(ctx context.Context, db *store.Store, tx *ent.Tx, j turnstate.Job, state *State) error {
	return WriteCheckpointForState(ctx, db, tx, j, state, run.StateRunning)
}

func WriteCheckpointForState(ctx context.Context, db *store.Store, tx *ent.Tx, j turnstate.Job, state *State, expected run.State) (err error) {
	defer func() {
		if err != nil && !errors.Is(err, context.Canceled) {
			err = &host.CheckpointError{Cause: err}
		}
	}()
	if j.Tick != nil {
		running, err := tx.Run.Query().Where(run.IDEQ(j.Turn), run.ConversationIDEQ(j.Conversation),
			run.BackgroundTickEQ(true), run.StateEQ(expected)).Exist(ctx)
		if err != nil {
			return err
		}
		if !running {
			return context.Canceled
		}
		return nil
	}
	persisted, raw, err := marshalCheckpoint(state)
	if err != nil {
		return err
	}
	if _, err := db.LockConversation(ctx, tx, j.Conversation); err != nil {
		return err
	}
	count, err := tx.Run.Update().Where(run.IDEQ(j.Turn), run.ConversationIDEQ(j.Conversation), run.StateEQ(expected)).
		SetCheckpoint(raw).Save(ctx)
	if err != nil {
		return err
	}
	if count == 0 {
		return context.Canceled
	}
	sleeping := state.Runtime != nil && state.Runtime.WakeAt != 0
	if err := CheckpointPlanClock(ctx, tx, j, host.Now(), sleeping || state.Questions != nil); err != nil {
		return err
	}
	history, err := json.Marshal(persisted.History)
	if err != nil {
		return err
	}
	update := tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(j.Conversation), agentcontext.VersionEQ(state.ContextVersion)).
		SetHistory(history).AddVersion(1)
	if state.PromptWindow == nil {
		update.ClearPromptWindow()
	} else {
		update.SetPromptWindow(state.PromptWindow)
	}
	n, err := update.Save(ctx)
	if err != nil {
		return err
	}
	if n != 1 {
		return host.ErrBusy
	}
	AfterCommit(tx, func() {
		state.ContextVersion = persisted.ContextVersion
	})
	return nil
}

func (s *Service) Save(ctx context.Context, j turnstate.Job, state *State) error {
	return s.DB.Write(ctx, func(tx *ent.Tx) error { return WriteCheckpoint(ctx, s.DB, tx, j, state) })
}

func AfterCommit(tx *ent.Tx, apply func()) {
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			apply()
			return nil
		})
	})
}
