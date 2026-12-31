package coding

import (
	"context"

	session "clara/internal/selected/coding/code/store"
	wire "clara/pkg/appwire"
	"clara/pkg/core"
	acp "github.com/coder/acp-go-sdk"
)

func (c *Conversation) queueEntry(input core.QueuedInput) (wire.QueuedInput, error) {
	files, err := c.Store.InputAttachments(input.Message)
	if err != nil {
		return wire.QueuedInput{}, err
	}
	item := wire.QueuedInput{ID: input.ID, Sequence: input.Sequence, Mode: "steer", Text: session.Text(input.Message), Attachments: attachmentsView(files)}
	if input.FollowUp {
		item.Mode = "followup"
	}
	if input.Message.Metadata != nil {
		item.QuestionID = input.Message.Metadata.QuestionID
	}
	return item, nil
}

func (c *Conversation) acpQueue() (wire.InputQueue, error) {
	q := c.Session.InputQueue()
	out := wire.InputQueue{Version: q.Version}
	for _, input := range q.Pending {
		item, err := c.queueEntry(input)
		if err != nil {
			return out, err
		}
		out.Pending = append(out.Pending, item)
	}
	for _, input := range q.Returned {
		item, err := c.queueEntry(input)
		if err != nil {
			return out, err
		}
		out.Returned = append(out.Returned, item)
	}
	return out, nil
}

func (c *Conversation) acpWithdraw(ctx context.Context, req wire.Request) (wire.InputQueue, error) {
	q, err := c.acpQueue()
	if err != nil {
		return q, err
	}
	if q.Version == req.QueueVersion {
		for _, items := range [][]wire.QueuedInput{q.Pending, q.Returned} {
			for _, item := range items {
				if item.ID != req.SubmissionID {
					continue
				}
				if _, err := c.Session.Withdraw(ctx, item.ID, q.Version); err != nil {
					return wire.InputQueue{}, err
				}
				return wire.InputQueue{Version: q.Version + 1, Withdrawn: &item}, nil
			}
		}
	}
	return wire.InputQueue{}, acp.NewInvalidParams("pending input has changed")
}
