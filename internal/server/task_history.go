package server

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/event"
	"clara/internal/agent/host"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/pkg/appwire"
	"connectrpc.com/connect"
)

func (s *Server) GetTaskHistory(ctx context.Context, req *connect.Request[v1.GetTaskHistoryRequest]) (*connect.Response[v1.GetTaskHistoryResponse], error) {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if m.TaskId == "" || m.Before < 0 || m.After < 0 || (m.After != 0 && m.Before != 0) {
		return nil, s.rpcError(ctx, host.ErrInvalid)
	}
	if _, err = s.Agents.Conversations.Get(ctx, account.ID, m.Id); err != nil {
		return nil, s.rpcError(ctx, err)
	}
	query := s.Auth.DB.Event.Query().Where(event.ConversationIDEQ(m.Id), event.TaskIDEQ(m.TaskId), event.KindEQ("team.detail"))
	if m.Before > 0 {
		query.Where(event.IDLT(m.Before))
	}
	if m.After > 0 {
		query.Where(event.IDGT(m.After)).Order(ent.Asc(event.FieldID))
	} else {
		query.Order(ent.Desc(event.FieldID))
	}
	rows, err := query.Limit(appwire.TaskPageSize + 1).All(ctx)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	page := appwire.TaskHistory(rows, m.After > 0, func(row *ent.Event) appwire.TaskRecord { return appwire.TaskRecord{Sequence: row.ID, Text: row.Body} })
	out := &v1.GetTaskHistoryResponse{More: page.More}
	for _, row := range page.Events {
		out.Events = append(out.Events, &v1.Event{Sequence: row.Sequence, Kind: "team", Text: row.Text})
	}
	return connect.NewResponse(out), nil
}
