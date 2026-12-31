package adminapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/messagefeedback"
	"clara/ent/cloud/messagefeedbacksnapshotitem"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/internal/selected/observability/cloud/api"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
)

func ValidMessageFeedback(value v1.MessageFeedback) bool {
	return value == v1.MessageFeedback_MESSAGE_FEEDBACK_UNSPECIFIED ||
		value == v1.MessageFeedback_MESSAGE_FEEDBACK_POSITIVE ||
		value == v1.MessageFeedback_MESSAGE_FEEDBACK_NEGATIVE
}

func asAdminFeedback(value *ent.MessageFeedback, labels map[string]string) *v1.AdminMessageFeedbackEntry {
	entry := &v1.AdminMessageFeedbackEntry{
		Id: value.ID, Account: observabilityapi.AccountReference(labels, value.AccountID, ""), ConversationId: value.ConversationID,
		ConversationTitle: value.ConversationTitle, Feedback: v1.MessageFeedback(value.Feedback),
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
	if value.MessageID != nil {
		entry.MessageId = *value.MessageID
	}
	if value.TurnID != nil {
		entry.TurnId = *value.TurnID
	}
	return entry
}

type feedbackCursor struct {
	At int64
	ID int64
}

func (s AdminAPI) ListAdminMessageFeedback(ctx context.Context, req *connect.Request[v1.ListAdminMessageFeedbackRequest]) (*connect.Response[v1.ListAdminMessageFeedbackResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	input := req.Msg
	if !observabilityapi.ValidRange(input.From, input.Until) {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	const pageSize = 50
	entries := s.Auth.DB.MessageFeedback.Query().Where(messagefeedback.UpdatedAtGTE(input.From)).
		Order(ent.Desc(messagefeedback.FieldUpdatedAt, messagefeedback.FieldID)).Limit(pageSize + 1)
	if account := strings.TrimSpace(input.AccountId); account != "" {
		entries.Where(messagefeedback.AccountIDEQ(account))
	}
	if input.Until != 0 {
		entries.Where(messagefeedback.UpdatedAtLT(input.Until))
	}
	if input.Status != nil {
		if !ValidMessageFeedback(*input.Status) && *input.Status != v1.MessageFeedback_MESSAGE_FEEDBACK_EXECUTION_ERROR {
			return nil, s.RPCError(ctx, host.ErrInvalid)
		}
		entries.Where(messagefeedback.FeedbackEQ(int64(*input.Status)))
	}
	if input.Cursor != "" {
		if len(input.Cursor) > 128 {
			return nil, s.RPCError(ctx, host.ErrInvalid)
		}
		var cursor feedbackCursor
		raw, err := base64.RawURLEncoding.DecodeString(input.Cursor)
		if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.At <= 0 || cursor.ID <= 0 {
			return nil, s.RPCError(ctx, host.ErrInvalid)
		}
		entries.Where(messagefeedback.Or(messagefeedback.UpdatedAtLT(cursor.At),
			messagefeedback.And(messagefeedback.UpdatedAtEQ(cursor.At), messagefeedback.IDLT(cursor.ID))))
	}
	rows, err := entries.All(ctx)
	if err != nil {
		return nil, s.RPCError(ctx, err)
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
	labels, err := observabilityapi.ObservabilityAPI{Context: s.Context}.AccountLabels(ctx, ids)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	for _, row := range rows {
		msg.Entries = append(msg.Entries, asAdminFeedback(row, labels))
	}
	result := connect.NewResponse(msg)
	result.Header().Set("Cache-Control", "private, no-store")
	return result, nil
}

func asFeedbackSnapshotItem(value *ent.MessageFeedbackSnapshotItem) (*v1.FeedbackSnapshotItem, error) {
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

func (s AdminAPI) GetAdminMessageFeedback(ctx context.Context, req *connect.Request[v1.GetAdminMessageFeedbackRequest]) (*connect.Response[v1.GetAdminMessageFeedbackResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	input := req.Msg
	if input.Id <= 0 || input.Before < 0 {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	const pageSize = 25
	var entry *ent.MessageFeedback
	var rows []*ent.MessageFeedbackSnapshotItem
	err := s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		entry, err = tx.MessageFeedback.Get(ctx, input.Id)
		if err != nil || entry.TurnID != nil {
			return err
		}
		items := tx.MessageFeedbackSnapshotItem.Query().Where(messagefeedbacksnapshotitem.FeedbackIDEQ(entry.ID)).
			Order(ent.Desc(messagefeedbacksnapshotitem.FieldPosition)).Limit(pageSize + 1)
		if input.Before != 0 {
			items.Where(messagefeedbacksnapshotitem.PositionLT(input.Before))
		}
		rows, err = items.All(ctx)
		return err
	})
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	labels, err := observabilityapi.ObservabilityAPI{Context: s.Context}.AccountLabels(ctx, []string{entry.AccountID})
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	failure, detail := endpoint.StoredError(entry.ExecutionError)
	msg := &v1.GetAdminMessageFeedbackResponse{Entry: asAdminFeedback(entry, labels), ExecutionError: failure, ErrorDetail: detail}
	if len(rows) > pageSize {
		rows = rows[:pageSize]
		msg.NextBefore = rows[len(rows)-1].Position
	}
	for _, row := range slices.Backward(rows) {
		item, err := asFeedbackSnapshotItem(row)
		if err != nil {
			return nil, s.RPCError(ctx, err)
		}
		msg.Items = append(msg.Items, item)
	}
	result := connect.NewResponse(msg)
	result.Header().Set("Cache-Control", "private, no-store")
	return result, nil
}
