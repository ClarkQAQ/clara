package channel

import (
	"bytes"
	"context"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/channelinput"
	"clara/ent/cloud/message"
	"clara/ent/cloud/turninput"
	"clara/internal/selected/channels/cloud/wire"
	store "clara/internal/store/cloud"
	entsql "entgo.io/ent/dialect/sql"
)

type typingDestination struct {
	bindingID string
	topicID   int
}

type typingRoute struct {
	binding Binding
	options wire.TypingOptions
}

func (r typingRoute) matches(other typingRoute) bool {
	return r.binding.Platform == other.binding.Platform && r.binding.Peer == other.binding.Peer &&
		bytes.Equal(r.binding.Credential, other.binding.Credential) && r.options == other.options
}

type typingWorker struct {
	route  typingRoute
	cancel context.CancelFunc
	done   <-chan struct{}
}

// TrackTyping keeps channel indicators active while an agent processes a turn.
func (s *Service) TrackTyping(ctx context.Context, owner, turn string) {
	s.trackTyping(ctx, owner, turn, 4*time.Second, 5*time.Second)
}

func (s *Service) trackTyping(ctx context.Context, owner, turn string, telegramInterval, wechatInterval time.Duration) {
	if s.key == nil {
		return
	}
	ctx = store.WithoutDebugLogging(ctx)
	ticker := time.NewTicker(min(telegramInterval, wechatInterval))
	defer ticker.Stop()
	active := make(map[typingDestination]typingWorker)
	defer func() {
		for _, worker := range active {
			worker.cancel()
		}
		for _, worker := range active {
			<-worker.done
		}
	}()
	for ctx.Err() == nil {
		routes, err := s.typingRoutes(ctx, owner, turn)
		if err == nil {
			var stopping []<-chan struct{}
			for key, worker := range active {
				if route, ok := routes[key]; ok && worker.route.matches(route) {
					continue
				}
				worker.cancel()
				stopping = append(stopping, worker.done)
				delete(active, key)
			}
			// Finish clearing an old indicator before a replacement starts.
			for _, done := range stopping {
				<-done
			}
			for key, route := range routes {
				if _, ok := active[key]; ok || ctx.Err() != nil {
					continue
				}
				interval := telegramInterval
				if route.binding.Platform == string(channelbinding.PlatformWechat) {
					interval = wechatInterval
				}
				lifetime, cancel := context.WithCancel(ctx)
				done := make(chan struct{})
				active[key] = typingWorker{route: route, cancel: cancel, done: done}
				go func() {
					defer close(done)
					s.runTyping(lifetime, route, interval)
				}()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) typingRoutes(ctx context.Context, owner, turn string) (map[typingDestination]typingRoute, error) {
	var rows []*ent.ChannelInput
	err := s.database.Read(ctx, func(tx *ent.Tx) error {
		var err error
		rows, err = tx.ChannelInput.Query().Where(
			channelinput.HasBindingWith(channelbinding.AccountIDEQ(owner), channelbinding.EnabledEQ(true),
				channelbinding.HasAccountWith(account.DisabledEQ(false)), s.availableBindings()),
			channelinput.HasMessageWith(message.HasTurnInputsWith(turninput.TurnIDEQ(turn), turninput.DeliveredEQ(true))),
		).WithBinding().Order(channelinput.ByMessageID(entsql.OrderDesc())).All(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	routes := make(map[typingDestination]typingRoute)
	for _, row := range rows {
		if row.Edges.Binding == nil {
			continue
		}
		binding := bindingValue(row.Edges.Binding)
		key := typingDestination{bindingID: row.BindingID}
		if binding.Platform == string(channelbinding.PlatformTelegram) {
			// An older input cannot tell us which topic should receive the indicator.
			if row.Metadata == nil {
				continue
			}
			key.topicID = row.Metadata.TopicID
		}
		if _, ok := routes[key]; ok {
			continue
		}
		options := wire.TypingOptions{TopicID: key.topicID}
		if binding.Platform == string(channelbinding.PlatformWechat) {
			var err error
			options.ContextToken, err = s.openDeliveryKey(binding.ID, row.ReplyKey)
			if err != nil || options.ContextToken == "" {
				continue
			}
		}
		routes[key] = typingRoute{binding: binding, options: options}
	}
	return routes, nil
}

func (s *Service) runTyping(ctx context.Context, route typingRoute, interval time.Duration) {
	var sender wire.Sender
	switch route.binding.Platform {
	case string(channelbinding.PlatformTelegram):
		if s.telegram.adapter == nil {
			return
		}
		sender = s.telegram.adapter.ForPeer(route.binding.Peer)
	case string(channelbinding.PlatformWechat):
		adapter, err := s.adapter(route.binding)
		if err != nil {
			return
		}
		defer adapter.Close()
		sender = adapter
	}
	provider, ok := sender.(wire.TypingSender)
	if !ok {
		return
	}
	var session, attempted wire.TypingSession
	defer func() {
		if attempted != nil {
			clear, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.blobs.Limits().HTTPTimeout)
			defer cancel()
			_ = attempted.SetTyping(clear, false)
		}
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		request, cancel := context.WithTimeout(ctx, s.blobs.Limits().HTTPTimeout)
		if session == nil {
			var err error
			session, err = provider.Typing(request, route.options)
			if err != nil {
				session = nil
			}
		}
		if session != nil && request.Err() == nil {
			attempted = session
			if err := session.SetTyping(request, true); err != nil {
				session = nil
			}
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
