package agent

import (
	"context"
	"encoding/json"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/automationmessage"
	"clara/ent/cloud/automationrun"
	"clara/internal/agent/prompts"
	"clara/pkg/tool"
)

const inboxReadToolName = "inbox_read"

var inboxNotice = prompts.MustRender("automation-input", nil)

type inboxReadInput struct {
	MessageID string `json:"message_id" description:"The full inbox_message_id from the internal inbox notification header."`
}

type inboxReadResult struct {
	Task    string          `json:"task"`
	Source  string          `json:"source"`
	Message json.RawMessage `json:"message"`
}

func inboxSource(key string) string {
	switch {
	case strings.HasPrefix(key, "imap:"):
		return "imap"
	case strings.HasPrefix(key, "manual:"):
		return "manual"
	default:
		return "http"
	}
}

func (s *Service) inboxReadTool(account string) tool.Tool {
	return tool.Func(tool.Definition{
		Name: inboxReadToolName, OutputSchema: tool.TextSchema(), Description: prompts.MustRender("tool-inbox_read", nil),
		Effects: []tool.Effect{tool.EffectRead},
	}, func(ctx context.Context, in inboxReadInput) (tool.Result, error) {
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
			result, err = resultJSON(inboxReadResult{
				Task: row.Edges.Run.Prompt, Source: inboxSource(row.SourceKey), Message: json.RawMessage(row.RawJSON),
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
