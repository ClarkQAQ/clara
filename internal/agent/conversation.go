package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"clara-cloud/internal/db/query"
	"clara-cloud/internal/relay"
	"clara-code/pkg/model"
	"clara-code/pkg/tool"
	"clara-code/pkg/util/id"
)

type persistentPlan struct {
	s *Service
	j job
}

func (p persistentPlan) GetPlan(ctx context.Context) (tool.PlanState, error) {
	var plan tool.PlanState
	var raw string
	planBody, err := p.s.DB.Q.AgentPlan(ctx, p.j.conversation)
	if err == nil {
		raw = planBody
	}
	if errors.Is(err, sql.ErrNoRows) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	return plan, json.Unmarshal([]byte(raw), &plan)
}

func (p persistentPlan) SetPlan(ctx context.Context, plan tool.PlanState) error {
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return p.s.Emit(ctx, p.j.conversation, p.j.turn, "plan", string(raw))
}

func (s *Service) SetPlanMode(ctx context.Context, account, conversation string, enabled bool) error {
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		item, err := mutableConversation(ctx, query.New(tx), account, conversation)
		if err != nil {
			return err
		}
		if item.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if item.Archived != 0 {
			return ErrArchived
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		if err := query.New(tx).SetAgentPlanMode(ctx, query.SetAgentPlanModeParams{PlanMode: flag(enabled), ID: conversation}); err != nil {
			return err
		}
		return insertEvent(ctx, tx, conversation, "", "mode", "")
	})
}

type historySource struct {
	version int64
	history []model.Message
}

func readHistory(ctx context.Context, tx *sql.Tx, conversation string) (historySource, error) {
	value, err := query.New(tx).AgentWorkingContext(ctx, conversation)
	source := historySource{version: value.Version}
	if err != nil {
		return source, err
	}
	if err := json.Unmarshal(value.History, &source.history); err != nil {
		return source, err
	}
	source.history = removeLegacyPrompt(source.history)
	return source, nil
}

func (s *Service) Branch(ctx context.Context, account, conversation, title, messageID string) (query.Conversation, error) {
	var out query.Conversation
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		source, err := mutableConversation(ctx, query.New(tx), account, conversation)
		if err != nil {
			return err
		}
		if source.Kind != "ordinary" {
			return ErrNotOrdinary
		}
		if source.Temporary != 0 {
			return ErrTemporaryConversation
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		title = strings.TrimSpace(title)
		if title == "" {
			runes := []rune(source.Title)
			title = "分支 · " + string(runes[:min(110, len(runes))])
		}
		if len([]rune(title)) > 120 {
			return ErrInvalid
		}
		var through int64
		var history historySource
		if messageID == "" {
			history, err = readHistory(ctx, tx, conversation)
		} else {
			project, err := readProject(ctx, query.New(tx), account, source.GroupID)
			if err != nil {
				return err
			}
			history.history, through, err = branchHistory(ctx, tx, conversation, messageID, workspaceRoot(project))
			if err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
		raw, err := json.Marshal(history.history)
		if err != nil {
			return err
		}
		key := id.New("chat")
		err = query.New(tx).InsertAgentBranch(ctx, query.InsertAgentBranchParams{
			ID: key, AccountID: account, Title: title, Kind: "ordinary", UpdatedAt: now(), Seed: raw, GroupID: source.GroupID,
		})
		if err != nil {
			return err
		}
		err = query.New(tx).CopyAgentBranchMessages(ctx, query.CopyAgentBranchMessagesParams{BranchID: key, SourceID: conversation, Through: through})
		if err != nil {
			return err
		}
		out, err = query.New(tx).Conversation(ctx, query.ConversationParams{AccountID: account, ID: key})
		return err
	})
	return out, err
}

func branchHistory(ctx context.Context, tx *sql.Tx, conversation, messageID, root string) ([]model.Message, int64, error) {
	var through int64
	var raw []byte
	branchPoint, err := query.New(tx).AgentBranchCheckpoint(ctx, query.AgentBranchCheckpointParams{ConversationID: conversation, MessageID: messageID})
	if err == nil {
		through, raw = branchPoint.Sequence, branchPoint.Checkpoint
	}
	if err != nil {
		return nil, 0, err
	}
	if len(raw) > 0 {
		var state checkpoint
		if err := json.Unmarshal(raw, &state); err != nil {
			return nil, 0, err
		}
		state.recoverPending()
		if history := removeLegacyPrompt(state.History); len(history) > 0 {
			return history, through, nil
		}
	}
	rows, err := query.New(tx).AgentBranchMessages(ctx, query.AgentBranchMessagesParams{
		ConversationID: conversation, Sequence: through, ProjectWorkspace: flag(root != ""),
	})
	if err != nil {
		return nil, 0, err
	}
	var history []model.Message
	for _, row := range rows {
		message, err := visibleHistoryMessage(row.Role, row.Body, row.Attachments, root)
		if err != nil {
			return nil, 0, err
		}
		history = append(history, message)
	}
	return history, through, nil
}

func (s *Service) Compress(ctx context.Context, account, conversation string) error {
	selected, err := mutableConversation(ctx, s.DB.Q, account, conversation)
	if err != nil {
		return err
	}
	if selected.Temporary != 0 {
		ctx = relay.WithoutRequestBodyLogging(ctx)
	}
	language, modelErr := s.languageModel(ctx, account, selected.ModelAlias, selected.ReasoningEffort)
	if modelErr != nil || language == nil {
		return ErrInvalid
	}
	var source historySource
	err = s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := mutableConversation(ctx, query.New(tx), account, conversation); err != nil {
			return err
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		var err error
		source, err = readHistory(ctx, tx, conversation)
		return err
	})
	if err != nil {
		return err
	}
	compactor := modelCompactor(language)
	compactor.Force = true
	history, err := compactor.Fit(ctx, language, "", source.history, nil)
	if err != nil || len(history) == 0 {
		return ErrInvalid
	}
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := mutableConversation(ctx, query.New(tx), account, conversation); err != nil {
			return err
		}
		if err := ensureIdle(ctx, tx, conversation); err != nil {
			return err
		}
		return replaceAgentHistory(ctx, tx, conversation, source.version, history)
	})
}
