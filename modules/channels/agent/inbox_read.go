package messaging

import (
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/ent/cloud/automationmessage"
	"clara/ent/cloud/automationrun"
	automations "clara/internal/selected/automation/cloud"
	msgcontract "clara/internal/selected/channels/agent/contract"
	"clara/internal/selected/chat/cloud/prompts"
	"clara/pkg/tool"
)

var InboxNotice = prompts.MustRender("automation-input", nil)

type InboxReadInput struct {
	MessageID string `json:"message_id" description:"message_id from inbox list or inbox_message_id from a notification."`
}

type InboxReadResult struct {
	AutomationID string          `json:"automation_id"`
	Task         string          `json:"task"`
	Source       string          `json:"source"`
	Message      json.RawMessage `json:"message"`
}

func (s *Service) InboxReadTool(account string) tool.Tool {
	return tool.Func(tool.Definition{
		Name: msgcontract.InboxReadToolName, OutputSchema: tool.TextSchema(), Description: prompts.MustRender("tool-clara__inbox__read", nil),
		Effects: []tool.Effect{tool.EffectRead},
	}, func(ctx context.Context, in InboxReadInput) (tool.Result, error) {
		var result tool.Result
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
				return err
			}
			row, err := tx.AutomationMessage.Query().Where(
				automationmessage.RunIDEQ(in.MessageID), automationmessage.DeletedAtEQ(0),
				automationmessage.HasRunWith(automationrun.AccountIDEQ(account)),
			).WithRun().Only(ctx)
			if err != nil {
				return err
			}
			result, err = tool.JSONResult(InboxReadResult{
				AutomationID: row.AutomationID, Task: row.Edges.Run.Prompt, Source: automations.InboxSource(row.SourceKey), Message: json.RawMessage(row.RawJSON),
			})
			if err != nil || row.ReadByClara {
				return err
			}
			return tx.AutomationMessage.UpdateOneID(row.ID).SetReadByClara(true).Exec(ctx)
		})
		if ent.IsNotFound(err) {
			return tool.ErrorResult("Inbox message unavailable."), nil
		}
		if err != nil {
			return tool.Result{}, err
		}
		// Keep the original JSON number literals even outside JavaScript's
		// representable range. Scripts may parse the string for inspection.
		result.ScriptValue = result.Content
		return result, nil
	})
}
