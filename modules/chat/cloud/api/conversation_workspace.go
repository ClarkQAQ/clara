package chatapi

import (
	"context"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/cloud/cloud/endpoint"
	"clara/internal/selected/settings/cloud/preferences"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func (s ChatAPI) WatchConversationWorkspace(ctx context.Context, req *connect.Request[v1.WatchConversationWorkspaceRequest], stream *connect.ServerStream[v1.WatchConversationWorkspaceResponse]) error {
	return s.StreamConversationWorkspace(ctx, req, stream.Send)
}

func (s ChatAPI) StreamConversationWorkspace(ctx context.Context, req *connect.Request[v1.WatchConversationWorkspaceRequest], send func(*v1.WatchConversationWorkspaceResponse) error) error {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return err
	}
	if req.Msg.TimelineAfter < 0 {
		return endpoint.PublicConnectError(connect.CodeInvalidArgument, "timeline_cursor_invalid", "The timeline cursor is invalid")
	}
	store := s.Auth.DB
	activityChanges, stopActivity := store.WatchAccountActivity(account.ID)
	defer stopActivity()
	timelineID, cursor := req.Msg.ConversationId, req.Msg.TimelineAfter
	var timelineChanges <-chan struct{}
	var stopTimeline func()
	if timelineID != "" {
		timelineChanges, stopTimeline = store.WatchTimeline(timelineID)
	}
	defer func() {
		if stopTimeline != nil {
			stopTimeline()
		}
	}()

	previous, err := s.ReadConversationWorkspace(ctx, account.ID)
	if err != nil {
		return s.RPCError(ctx, err)
	}
	if err := send(&v1.WatchConversationWorkspaceResponse{
		Update: &v1.WatchConversationWorkspaceResponse_Snapshot{Snapshot: previous},
	}); err != nil {
		return err
	}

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
		return send(&v1.WatchConversationWorkspaceResponse{
			Update: &v1.WatchConversationWorkspaceResponse_TimelineError{TimelineError: &v1.TimelineSubscriptionError{Code: code}},
		})
	}
	sendTimeline := func() error {
		err := s.DrainTimelineEvents(ctx, account.ID, timelineID, &cursor, func(event *v1.Event) error {
			return send(&v1.WatchConversationWorkspaceResponse{
				Update: &v1.WatchConversationWorkspaceResponse_TimelineEvent{TimelineEvent: event},
			})
		})
		if err != nil {
			return sendTimelineError(err)
		}
		return nil
	}
	if timelineChanges != nil {
		if err := sendTimeline(); err != nil {
			return err
		}
	}
	sendChanges := func() error {
		current, err := s.ReadConversationWorkspace(ctx, account.ID)
		if err != nil {
			return s.RPCError(ctx, err)
		}
		changes := diffConversationWorkspace(previous, current)
		previous = current
		if changes == nil {
			return nil
		}
		return send(&v1.WatchConversationWorkspaceResponse{
			Update: &v1.WatchConversationWorkspaceResponse_Changes{Changes: changes},
		})
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-heartbeat.C:
			if _, err := s.Account(ctx, req.Header()); err != nil {
				return err
			}
			if err := send(&v1.WatchConversationWorkspaceResponse{}); err != nil {
				return err
			}
		case <-timelineChanges:
			if err := sendTimeline(); err != nil {
				return err
			}
		case <-activityChanges:
			if err := sendChanges(); err != nil {
				return err
			}
		}
	}
}

func (s ChatAPI) ReadConversationWorkspace(ctx context.Context, account string) (*v1.ConversationWorkspaceSnapshot, error) {
	result := &v1.ConversationWorkspaceSnapshot{}
	err := s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		conversations, err := listedConversations(ctx, tx.Client(), account)
		if err != nil {
			return err
		}
		activity, err := readConversationActivity(ctx, tx, account, conversations)
		if err != nil {
			return err
		}
		result.Sidebar, err = readSidebar(ctx, tx.Client(), account)
		if err != nil {
			return err
		}

		result.Entries = make([]*v1.ConversationWorkspaceEntry, 0, len(conversations))
		for i, row := range conversations {
			result.Entries = append(result.Entries, &v1.ConversationWorkspaceEntry{
				Conversation: AsConversation(row), Activity: activity[i],
			})
		}
		result.SidebarSettings, err = readWorkspaceSidebarSettings(ctx, tx, account)
		return err
	})
	return result, err
}

func readWorkspaceSidebarSettings(ctx context.Context, tx *ent.Tx, account string) (*v1.ConversationWorkspaceSidebarSettings, error) {
	result := &v1.ConversationWorkspaceSidebarSettings{}
	row, err := tx.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).
		Select(accountpreference.FieldSidebar, accountpreference.FieldSidebarVersion).Only(ctx)
	if ent.IsNotFound(err) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	result.Version = row.SidebarVersion
	result.Settings, err = preferences.DecodeSidebar(row.Sidebar)
	return result, err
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
