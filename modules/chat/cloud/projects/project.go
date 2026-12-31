package projects

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/workspace"
	"clara/internal/selected/storage/cloud"
	store "clara/internal/store/cloud"
)

func (s *Service) RebaseProjectContext(ctx context.Context, tx *ent.Tx, id string, project *ent.SidebarGroup) error {
	if err := expireMovedReports(ctx, tx, id); err != nil {
		return err
	}
	chat, err := s.DB.LockConversation(ctx, tx, id)
	if err != nil {
		return err
	}
	working, err := tx.AgentContext.Query().Where(agentcontext.ConversationIDEQ(id)).Only(ctx)
	if err != nil {
		return err
	}
	var root string
	if project.ID != "" {
		root, err = blob.ProjectFolder(ctx, tx.Client(), project.AccountID, project.WorkspaceFolderID)
		if err != nil {
			return err
		}
	}
	query := tx.Message.Query().Where(message.ConversationIDEQ(id), chatlog.ConversationalMessage(), store.WithoutUndeliveredSubmission())
	history, err := s.Workspace.RebuildHistory(ctx, tx, query, id, root)
	if err != nil {
		return err
	}
	if err := chatlog.ReplaceAgentHistory(ctx, tx, id, working.Version, history); err != nil {
		return err
	}
	if err := workspace.ResetProjectContextFloor(ctx, tx, chat); err != nil {
		return err
	}
	if err := tx.Run.Update().Where(run.ConversationIDEQ(id), run.KindEQ(run.KindOrdinary),
		run.CheckpointNotNil()).ClearCheckpoint().Exec(ctx); err != nil {
		return err
	}
	_, err = s.DB.AppendTimeline(ctx, tx, store.TimelineEvent{
		ConversationID: id, Kind: "plan", Body: "{}", CreatedAt: host.Now(),
	})
	return err
}
