package inspection

import (
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/event"
	"clara/ent/cloud/tooloutput"
	"clara/internal/selected/chat/cloud/activity"
	store "clara/internal/store/cloud"
	entsql "entgo.io/ent/dialect/sql"
)

func (s *Service) ToolCallDetails(ctx context.Context, account, id string, sequence int64) (input, output activity.ToolActivity, err error) {
	return s.toolCallDetails(ctx, account, id, sequence, 0, 0)
}

func (s *Service) toolCallDetails(ctx context.Context, account, id string, sequence, offset int64, limit int) (input, output activity.ToolActivity, err error) {
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		call, err := tx.Event.Query().Where(event.IDEQ(sequence), event.KindEQ("tool.call"),
			event.ConversationIDEQ(id), event.HasConversationWith(conversation.AccountIDEQ(account))).Only(ctx)
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(call.Body), &input); err != nil {
			return err
		}
		output.Status = input.Status
		result, err := tx.Event.Query().Where(event.ConversationIDEQ(id), event.TurnIDEQ(call.TurnID),
			event.KindEQ("tool.result"), event.BodyHasPrefix(activity.CallPrefix(sequence))).Order(event.ByID(entsql.OrderDesc())).First(ctx)
		if err == nil {
			return json.Unmarshal([]byte(result.Body), &output)
		}
		if !ent.IsNotFound(err) {
			return err
		}
		// The immutable result replaces the live events in one transaction.
		// Read both from this snapshot so the transition never loses a page.
		if limit > 0 && activity.ShellActivity(input.Name) && input.Status == "running" {
			return activity.LiveOutputPage(ctx, tx, call, offset, limit, &output)
		}
		return nil
	})
	return input, output, err
}

// ToolCallPage reads the requested window of live or immutable tool output.
// Both SQLite BLOB and PostgreSQL bytea use one-based byte positions for substr.
func (s *Service) ToolCallPage(ctx context.Context, account, id string, sequence, offset int64) (input, output activity.ToolActivity, more bool, err error) {
	if offset < 0 {
		return input, output, false, errors.New("invalid tool output offset")
	}
	limit := max(s.Blobs.Limits().OutputBytes, utf8.UTFMax)
	input, output, err = s.toolCallDetails(ctx, account, id, sequence, offset, limit)
	if err != nil {
		return
	}
	if output.OutputRef != "" {
		if offset > output.OutputBytes {
			return input, output, false, errors.New("invalid tool output offset")
		}
		var rows []struct {
			Content []byte `json:"content"`
		}
		err = s.DB.ToolOutput.Query().Where(tooloutput.ConversationIDEQ(id), tooloutput.IDEQ(output.OutputRef)).
			Modify(func(q *entsql.Selector) {
				q.Select().AppendSelectExprAs(entsql.ExprFunc(func(b *entsql.Builder) {
					b.WriteString("substr(").Ident(tooloutput.FieldContent).WriteString(", ").Arg(offset + 1).WriteString(", ").Arg(limit + 1).WriteByte(')')
				}), tooloutput.FieldContent)
			}).Scan(store.WithoutDebugLogging(ctx), &rows)
		if err != nil {
			return
		}
		if len(rows) == 0 {
			output.Incomplete = true
			return
		}
		output.Detail = string(rows[0].Content)
	} else if output.Status == "running" && activity.ShellActivity(input.Name) {
		if offset > output.OutputBytes && !output.Incomplete {
			return input, output, false, errors.New("invalid tool output offset")
		}
	} else {
		if offset > int64(len(output.Detail)) {
			return input, output, false, errors.New("invalid tool output offset")
		}
		output.Detail = output.Detail[offset:]
	}
	if offset > 0 {
		input.Detail = ""
	}
	if output.Detail != "" && !utf8.RuneStart(output.Detail[0]) {
		return input, output, false, errors.New("invalid tool output offset")
	}
	if len(output.Detail) > limit {
		for !utf8.RuneStart(output.Detail[limit]) {
			limit--
		}
		output.Detail = output.Detail[:limit]
		more = true
	}
	output.Offset = offset + int64(len(output.Detail))
	return
}
