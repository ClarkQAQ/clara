package server

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"slices"
	"sync"
	"time"

	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/cloud/cloud/endpoint"
	pages "clara/internal/selected/knowledge/cloud/rpc"
	"clara/internal/selected/personal-agent/cloud/api"
	storage "clara/internal/selected/storage/cloud/rpc"
	"clara/pkg/util/id"
	"connectrpc.com/connect"
)

type pageConnections struct {
	pages    sync.Map
	mu       sync.Mutex
	attempts map[authorizationKey]*authorizationAttempt
}

type pageConnection struct {
	account string
	done    <-chan struct{}
	set     chan []*v1.PageSubscription
}

func (s *endpoints) SetPageSubscriptions(ctx context.Context, req *connect.Request[v1.SetPageSubscriptionsRequest]) (*connect.Response[v1.SetPageSubscriptionsResponse], error) {
	return endpoint.AccountAction[v1.SetPageSubscriptionsResponse](ctx, s.Context, req.Header(), func(account string) error {
		raw, ok := s.state.pageEvents.pages.Load(req.Msg.ConnectionId)
		if !ok || raw.(*pageConnection).account != account {
			return fs.ErrNotExist
		}
		page := raw.(*pageConnection)
		keys := make(map[string]bool)
		for _, sub := range req.Msg.Subscriptions {
			if sub.GetKey() == "" || sub.Source == nil || keys[sub.Key] {
				return fs.ErrInvalid
			}
			keys[sub.Key] = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-page.done:
			return fs.ErrNotExist
		case page.set <- req.Msg.Subscriptions:
			return nil
		}
	})
}

type pageFrame = v1.WatchPageEventsResponse

func (s *endpoints) WatchPageEvents(ctx context.Context, req *connect.Request[v1.WatchPageEventsRequest], stream *connect.ServerStream[pageFrame]) error {
	account, err := s.Account(ctx, req.Header())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	connection := id.New("page")
	page := &pageConnection{account: account.ID, done: ctx.Done(), set: make(chan []*v1.PageSubscription)}
	s.state.pageEvents.pages.Store(connection, page)
	defer s.state.pageEvents.pages.Delete(connection)
	changes := s.Auth.DB.WatchPageChanges(account.ID)
	changes.SetAdmin(account.Admin)
	defer changes.Close()
	if err := stream.Send(&pageFrame{Update: &v1.WatchPageEventsResponse_ConnectionId{ConnectionId: connection}}); err != nil {
		return err
	}

	sendChanges := func(topics []string) error {
		msg := &v1.PageChanges{Topics: topics}
		if slices.Contains(topics, "preferences") {
			prefs, err := s.AccountPreferences().Read(ctx, account.ID)
			if err != nil {
				return s.PreferenceError(ctx, err)
			}
			msg.Preferences = prefs
		}
		return stream.Send(&pageFrame{Update: &v1.WatchPageEventsResponse_Changes{Changes: msg}})
	}
	if err := sendChanges([]string{"preferences"}); err != nil {
		return err
	}
	// Only the main loop writes the Connect stream. View cancellation also
	// unblocks producers waiting to deliver a frame to a slow connection.
	out := make(chan *pageFrame)
	active := make(map[string]context.CancelFunc)
	start := func(sub *v1.PageSubscription) {
		child, stop := context.WithCancel(ctx)
		active[sub.Key] = stop
		wg.Go(func() {
			send := func(frame *pageFrame) error {
				frame.Key = sub.Key
				select {
				case out <- frame:
					return nil
				case <-child.Done():
					return child.Err()
				}
			}
			err := s.runPageSubscription(child, account.ID, req.Header(), sub, send)
			end := &v1.PageSubscriptionEnd{}
			if err != nil {
				failure := connect.CodeOf(err)
				end.Code = int32(failure)
				end.Message = failure.String()
				var rpc *connect.Error
				if errors.As(err, &rpc) {
					end.Message = rpc.Message()
					for _, detail := range rpc.Details() {
						if value, err := detail.Value(); err == nil {
							if d, ok := value.(*v1.ErrorDetail); ok {
								end.Detail = d
								break
							}
						}
					}
				}
			}
			if child.Err() == nil {
				_ = send(&pageFrame{Update: &v1.WatchPageEventsResponse_End{End: end}})
			}
		})
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case next := <-page.set:
			keep := make(map[string]bool, len(next))
			for _, sub := range next {
				keep[sub.Key] = true
			}
			for key, stop := range active {
				if !keep[key] {
					stop()
					delete(active, key)
				}
			}
			for _, sub := range next {
				if active[sub.Key] == nil {
					start(sub)
				}
			}
		case frame := <-out:
			if active[frame.Key] == nil {
				continue
			}
			if err := stream.Send(frame); err != nil {
				return err
			}
		case <-changes.Ready():
			topics := changes.Take()
			if slices.Contains(topics, "profile") {
				current, err := s.Account(ctx, req.Header())
				if err != nil {
					return err
				}
				changes.SetAdmin(current.Admin)
			}
			if len(topics) > 0 {
				if err := sendChanges(topics); err != nil {
					return err
				}
			}
		case <-heartbeat.C:
			current, err := s.Account(ctx, req.Header())
			if err != nil {
				return err
			}
			changes.SetAdmin(current.Admin)
			if err := stream.Send(&pageFrame{}); err != nil {
				return err
			}
		}
	}
}

func (s *endpoints) runPageSubscription(ctx context.Context, account string, headers http.Header, sub *v1.PageSubscription, send func(*pageFrame) error) error {
	switch source := sub.Source.(type) {
	case *v1.PageSubscription_Workspace:
		return s.StreamConversationWorkspace(ctx, personalapi.Forwarded(headers, &v1.WatchConversationWorkspaceRequest{}), func(msg *v1.WatchConversationWorkspaceResponse) error {
			if msg.Update == nil {
				return nil
			}
			return send(&pageFrame{Update: &v1.WatchPageEventsResponse_Workspace{Workspace: msg}})
		})
	case *v1.PageSubscription_Timeline:
		watching := false
		return s.WatchTimeline(ctx, headers, source.Timeline.Id, source.Timeline.After, func(event *v1.Event) error {
			if event == nil {
				return nil
			}
			if endpoint.AnswerPreview(event) {
				if watching {
					return nil
				}
				watching = true
				return send(&pageFrame{Update: &v1.WatchPageEventsResponse_AnswerAfter{AnswerAfter: event.Sequence - 1}})
			}
			if event.Kind == "state" || event.Kind == "message" {
				watching = false
			}
			return send(&pageFrame{Update: &v1.WatchPageEventsResponse_Timeline{Timeline: event}})
		})
	case *v1.PageSubscription_Document:
		return pages.New(s.rpcHost()).StreamPage(ctx, personalapi.Forwarded(headers, source.Document), func(msg *v1.WatchKnowledgePageResponse) error {
			return send(&pageFrame{Update: &v1.WatchPageEventsResponse_Document{Document: msg}})
		})
	case *v1.PageSubscription_Shares:
		return storage.New(s.rpcHost()).StreamStorageShares(ctx, personalapi.Forwarded(headers, source.Shares), func(msg *v1.StorageShareActivity) error {
			return send(&pageFrame{Update: &v1.WatchPageEventsResponse_Shares{Shares: msg}})
		})
	case *v1.PageSubscription_Entry:
		return storage.New(s.rpcHost()).StreamStorageEntry(ctx, personalapi.Forwarded(headers, source.Entry), func(msg *v1.StorageEntryChanges) error {
			return send(&pageFrame{Update: &v1.WatchPageEventsResponse_Entry{Entry: msg}})
		})
	case *v1.PageSubscription_Logs:
		return s.StreamRequestLogs(ctx, personalapi.Forwarded(headers, source.Logs), func(msg *v1.WatchRequestLogsResponse) error {
			return send(&pageFrame{Update: &v1.WatchPageEventsResponse_Logs{Logs: msg}})
		})
	case *v1.PageSubscription_WechatId:
		return s.watchAuthorization(ctx, account, "wechat", source.WechatId, send)
	case *v1.PageSubscription_LoginId:
		if _, err := s.Admin(ctx, headers); err != nil {
			return err
		}
		return s.watchAuthorization(ctx, account, "login", source.LoginId, send)
	}
	return connect.NewError(connect.CodeInvalidArgument, nil)
}
