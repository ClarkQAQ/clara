package history

import (
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/internal/selected/chat/cloud/host"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

func ReplaceAgentHistory(ctx context.Context, tx *ent.Tx, owner string, version int64, history []model.Message) error {
	return InstallAgentHistory(ctx, tx, owner, version, history, prompt.Window{})
}

func InstallAgentHistory(ctx context.Context, tx *ent.Tx, owner string, version int64, history []model.Message, window prompt.Window) error {
	raw, err := json.Marshal(history)
	if err != nil {
		return err
	}
	update := tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(owner), agentcontext.VersionEQ(version)).SetHistory(raw).AddVersion(1)
	if window.Version != 0 && window.Matches(history) {
		body, err := window.Marshal()
		if err != nil {
			return err
		}
		update.SetPromptWindow(body)
	} else {
		update.ClearPromptWindow()
	}
	count, err := update.Save(ctx)
	if err != nil {
		return err
	}
	if count != 1 {
		return host.ErrBusy
	}
	return nil
}
