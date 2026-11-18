package server

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"clara-cloud/internal/db"
	"clara-cloud/internal/db/query"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func (s *Server) WatchConversationWorkspace(ctx context.Context, req *connect.Request[v1.WatchConversationWorkspaceRequest], stream *connect.ServerStream[v1.WatchConversationWorkspaceResponse]) error {
	account, err := s.account(ctx, req.Header())
	if err != nil {
		return err
	}
	if req.Msg.TimelineAfter < 0 {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("无效的时间线游标"))
	}
	conversations := s.Auth.DB.For(db.Conversations)
	watch := conversations.WatchConversationActivity(account.ID)
	defer watch.Close()

	previous, err := s.readConversationWorkspace(ctx, account.ID, watch.SetConversations)
	if err != nil {
		return s.rpcError(ctx, err)
	}
	if err := stream.Send(&v1.WatchConversationWorkspaceResponse{
		Update: &v1.WatchConversationWorkspaceResponse_Snapshot{Snapshot: previous},
	}); err != nil {
		return err
	}

	timelineID, cursor := req.Msg.ConversationId, req.Msg.TimelineAfter
	var timelineChanges <-chan struct{}
	var stopTimeline func()
	defer func() {
		if stopTimeline != nil {
			stopTimeline()
		}
	}()
	sendTimelineError := func(err error) error {
		var code v1.TimelineSubscriptionCode
		switch connect.CodeOf(err) {
		case connect.CodeNotFound:
			code = v1.TimelineSubscriptionCode_TIMELINE_SUBSCRIPTION_CODE_NOT_FOUND
		case connect.CodeFailedPrecondition:
			code = v1.TimelineSubscriptionCode_TIMELINE_SUBSCRIPTION_CODE_CURSOR_EXPIRED
		default:
			return err
		}
		timelineChanges = nil
		if stopTimeline != nil {
			stopTimeline()
			stopTimeline = nil
		}
		return stream.Send(&v1.WatchConversationWorkspaceResponse{
			Update: &v1.WatchConversationWorkspaceResponse_TimelineError{TimelineError: &v1.TimelineSubscriptionError{Code: code}},
		})
	}
	sendTimeline := func() error {
		err := s.drainTimelineEvents(ctx, timelineID, &cursor, func(event *v1.Event) error {
			return stream.Send(&v1.WatchConversationWorkspaceResponse{
				Update: &v1.WatchConversationWorkspaceResponse_TimelineEvent{TimelineEvent: event},
			})
		})
		if err != nil {
			return sendTimelineError(err)
		}
		return nil
	}
	if timelineID != "" {
		if _, err := s.Agents.Get(ctx, account.ID, timelineID); err != nil {
			if err := sendTimelineError(s.rpcError(ctx, err)); err != nil {
				return err
			}
		} else {
			timelineChanges, stopTimeline = conversations.WatchTimeline(timelineID)
			if err := sendTimeline(); err != nil {
				return err
			}
		}
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-heartbeat.C:
			if _, err := s.account(ctx, req.Header()); err != nil {
				return err
			}
			if err := stream.Send(&v1.WatchConversationWorkspaceResponse{}); err != nil {
				return err
			}
		case <-timelineChanges:
			if err := sendTimeline(); err != nil {
				return err
			}
		case <-watch.Changes:
			current, err := s.readConversationWorkspace(ctx, account.ID, watch.SetConversations)
			if err != nil {
				return s.rpcError(ctx, err)
			}
			changes := diffConversationWorkspace(previous, current)
			previous = current
			if changes == nil {
				continue
			}
			if err := stream.Send(&v1.WatchConversationWorkspaceResponse{
				Update: &v1.WatchConversationWorkspaceResponse_Changes{Changes: changes},
			}); err != nil {
				return err
			}
		}
	}
}

func (s *Server) readConversationWorkspace(ctx context.Context, account string, setConversations func([]string)) (*v1.ConversationWorkspaceSnapshot, error) {
	result := &v1.ConversationWorkspaceSnapshot{}
	err := s.Auth.DB.For(db.Conversations).Transaction(ctx, func(tx *sql.Tx) error {
		q := query.New(tx)
		conversations, err := q.ListConversations(ctx, account)
		if err != nil {
			return err
		}
		activity, err := q.ListConversationActivity(ctx, account)
		if err != nil {
			return err
		}
		result.Sidebar, err = readSidebar(ctx, q, account)
		if err != nil {
			return err
		}

		byID := make(map[string]*v1.ConversationActivity, len(activity))
		for _, row := range activity {
			byID[row.ID] = asConversationActivity(row)
		}
		ids := make([]string, 0, len(conversations))
		result.Entries = make([]*v1.ConversationWorkspaceEntry, 0, len(conversations))
		for _, row := range conversations {
			ids = append(ids, row.ID)
			result.Entries = append(result.Entries, &v1.ConversationWorkspaceEntry{
				Conversation: asConversation(row), Activity: byID[row.ID],
			})
		}
		// Register new conversation topics before a writer can commit changes for them.
		setConversations(ids)
		return nil
	})
	if err != nil {
		return nil, err
	}
	result.SidebarSettings, err = readWorkspaceSidebarSettings(ctx, s.Auth.DB, account)
	return result, err
}

func readWorkspaceSidebarSettings(ctx context.Context, q preferenceReader, account string) (*v1.ConversationWorkspaceSidebarSettings, error) {
	result := &v1.ConversationWorkspaceSidebarSettings{}
	var raw sql.NullString
	err := q.QueryRowContext(ctx, "SELECT sidebar,sidebar_version FROM account_preferences WHERE account_id=?", account).Scan(&raw, &result.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	if raw.Valid {
		result.Settings = &v1.SidebarSettings{}
		if err := protojson.Unmarshal([]byte(raw.String), result.Settings); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func diffConversationWorkspace(previous, current *v1.ConversationWorkspaceSnapshot) *v1.ConversationWorkspaceChanges {
	changes := &v1.ConversationWorkspaceChanges{}
	oldEntries := make(map[string]*v1.ConversationWorkspaceEntry, len(previous.Entries))
	for _, entry := range previous.Entries {
		oldEntries[entry.Conversation.Id] = entry
	}
	for _, entry := range current.Entries {
		id := entry.Conversation.Id
		if !proto.Equal(oldEntries[id], entry) {
			changes.Upserts = append(changes.Upserts, entry)
		}
		delete(oldEntries, id)
	}
	for _, entry := range previous.Entries {
		if _, removed := oldEntries[entry.Conversation.Id]; removed {
			changes.RemovedIds = append(changes.RemovedIds, entry.Conversation.Id)
		}
	}
	if !proto.Equal(previous.Sidebar, current.Sidebar) {
		changes.Sidebar = current.Sidebar
	}
	if !proto.Equal(previous.SidebarSettings, current.SidebarSettings) {
		changes.SidebarSettings = current.SidebarSettings
	}
	if len(changes.Upserts) == 0 && len(changes.RemovedIds) == 0 && changes.Sidebar == nil && changes.SidebarSettings == nil {
		return nil
	}
	return changes
}
