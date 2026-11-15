package server

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
)

func validMessageFeedback(value v1.MessageFeedback) bool {
	return value == v1.MessageFeedback_MESSAGE_FEEDBACK_UNSPECIFIED ||
		value == v1.MessageFeedback_MESSAGE_FEEDBACK_POSITIVE ||
		value == v1.MessageFeedback_MESSAGE_FEEDBACK_NEGATIVE
}

func asAdminFeedback(value query.MessageFeedback, labels map[string]string) *v1.AdminMessageFeedbackEntry {
	return &v1.AdminMessageFeedbackEntry{
		Id: value.ID, Account: accountReference(labels, value.AccountID, ""), ConversationId: value.ConversationID,
		ConversationTitle: value.ConversationTitle, MessageId: value.MessageID, Feedback: v1.MessageFeedback(value.Feedback),
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
}

type feedbackCursor struct {
	At int64
	ID int64
}

func (s *Server) ListAdminMessageFeedback(ctx context.Context, req *connect.Request[v1.ListAdminMessageFeedbackRequest]) (*connect.Response[v1.ListAdminMessageFeedbackResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	input := req.Msg
	if !validRange(input.From, input.Until) {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	const pageSize = 50
	params := query.ListMessageFeedbackParams{
		AccountID: strings.TrimSpace(input.AccountId), From: input.From, Until: input.Until,
		Feedback: -1, PageSize: pageSize + 1,
	}
	if input.Status != nil {
		if !validMessageFeedback(*input.Status) {
			return nil, s.rpcError(ctx, agent.ErrInvalid)
		}
		params.Feedback = int64(*input.Status)
	}
	if input.Cursor != "" {
		if len(input.Cursor) > 128 {
			return nil, s.rpcError(ctx, agent.ErrInvalid)
		}
		var cursor feedbackCursor
		raw, err := base64.RawURLEncoding.DecodeString(input.Cursor)
		if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.At <= 0 || cursor.ID <= 0 {
			return nil, s.rpcError(ctx, agent.ErrInvalid)
		}
		params.BeforeUpdatedAt, params.BeforeID = cursor.At, cursor.ID
	}
	rows, err := s.Auth.DB.For(db.Conversations).Q.ListMessageFeedback(ctx, params)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	msg := &v1.ListAdminMessageFeedbackResponse{}
	if len(rows) > pageSize {
		last := rows[pageSize-1]
		raw, _ := json.Marshal(feedbackCursor{At: last.UpdatedAt, ID: last.ID})
		msg.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
		rows = rows[:pageSize]
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.AccountID)
	}
	labels, err := s.accountLabels(ctx, ids)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	for _, row := range rows {
		msg.Entries = append(msg.Entries, asAdminFeedback(row, labels))
	}
	result := connect.NewResponse(msg)
	result.Header().Set("Cache-Control", "private, no-store")
	return result, nil
}

func asFeedbackSnapshotItem(value query.MessageFeedbackSnapshotItem) (*v1.FeedbackSnapshotItem, error) {
	msg := &v1.FeedbackSnapshotItem{Position: value.Position, TurnId: value.TurnID, CreatedAt: value.CreatedAt}
	switch value.Kind {
	case "message":
		message := &v1.FeedbackSnapshotMessage{}
		if err := protojson.Unmarshal([]byte(value.Body), message); err != nil {
			return nil, err
		}
		msg.Content = &v1.FeedbackSnapshotItem_Message{Message: message}
	case "tool":
		tool := &v1.FeedbackSnapshotTool{}
		if err := protojson.Unmarshal([]byte(value.Body), tool); err != nil {
			return nil, err
		}
		msg.Content = &v1.FeedbackSnapshotItem_Tool{Tool: tool}
	default:
		return nil, fmt.Errorf("invalid feedback snapshot item kind %q", value.Kind)
	}
	return msg, nil
}

func (s *Server) GetAdminMessageFeedback(ctx context.Context, req *connect.Request[v1.GetAdminMessageFeedbackRequest]) (*connect.Response[v1.GetAdminMessageFeedbackResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	input := req.Msg
	if input.Id <= 0 || input.Before < 0 {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	const pageSize = 25
	var entry query.MessageFeedback
	var rows []query.MessageFeedbackSnapshotItem
	err := s.Auth.DB.For(db.Conversations).Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		var err error
		entry, err = q.GetMessageFeedback(ctx, input.Id)
		if err != nil {
			return err
		}
		rows, err = q.ListMessageFeedbackSnapshot(ctx, query.ListMessageFeedbackSnapshotParams{
			FeedbackID: entry.ID, BeforePosition: input.Before, PageSize: pageSize + 1,
		})
		return err
	})
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	labels, err := s.accountLabels(ctx, []string{entry.AccountID})
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	msg := &v1.GetAdminMessageFeedbackResponse{Entry: asAdminFeedback(entry, labels)}
	if len(rows) > pageSize {
		rows = rows[:pageSize]
		msg.NextBefore = rows[len(rows)-1].Position
	}
	for _, row := range slices.Backward(rows) {
		item, err := asFeedbackSnapshotItem(row)
		if err != nil {
			return nil, s.rpcError(ctx, err)
		}
		msg.Items = append(msg.Items, item)
	}
	result := connect.NewResponse(msg)
	result.Header().Set("Cache-Control", "private, no-store")
	return result, nil
}
