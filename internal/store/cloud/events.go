package cloud

import (
	"context"
	"sync"

	ent "clara/ent/cloud"
)

type eventTopic struct {
	pageTopic        string
	deliveryID       string
	requestLogs      bool
	deviceTargets    bool
	accountID        string
	conversationID   string
	storageOwnerID   string
	channelBindingID string
}

type eventWatches struct {
	mu        sync.Mutex
	listeners map[eventTopic]map[chan struct{}]struct{}
}

func (w *eventWatches) subscribe(topics ...eventTopic) (<-chan struct{}, func()) {
	wake := make(chan struct{}, 1)
	w.mu.Lock()
	if w.listeners == nil {
		w.listeners = make(map[eventTopic]map[chan struct{}]struct{})
	}
	for _, topic := range topics {
		if w.listeners[topic] == nil {
			w.listeners[topic] = make(map[chan struct{}]struct{})
		}
		w.listeners[topic][wake] = struct{}{}
	}
	w.mu.Unlock()

	return wake, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, topic := range topics {
			listeners := w.listeners[topic]
			delete(listeners, wake)
			if len(listeners) == 0 {
				delete(w.listeners, topic)
			}
		}
	}
}

func (w *eventWatches) notify(topic eventTopic) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for wake := range w.listeners[topic] {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (s *Store) WatchContainerChanges() (<-chan struct{}, func()) {
	return s.watches.subscribe(eventTopic{pageTopic: "containers"})
}

func (s *Store) WatchChannelBindings() (<-chan struct{}, func()) {
	return s.watches.subscribe(eventTopic{pageTopic: "channels"})
}

func (s *Store) WatchDelivery(id string) (<-chan struct{}, func()) {
	return s.watches.subscribe(eventTopic{deliveryID: id})
}

func (s *Store) WatchDeviceTargets() (<-chan struct{}, func()) {
	return s.watches.subscribe(eventTopic{deviceTargets: true})
}

func (s *Store) WatchAccountActivity(accountID string) (<-chan struct{}, func()) {
	return s.watches.subscribe(eventTopic{accountID: accountID})
}

// NotifyAccountActivity publishes an in-memory transition, such as a desktop link change.
func (s *Store) NotifyAccountActivity(accountID string) {
	s.watches.notify(eventTopic{accountID: accountID})
}

func (s *Store) WatchTimeline(conversationID string) (<-chan struct{}, func()) {
	return s.watches.subscribe(eventTopic{conversationID: conversationID})
}

func (s *Store) WatchStorage(owners ...string) (<-chan struct{}, func()) {
	topics := make([]eventTopic, len(owners))
	for i, owner := range owners {
		topics[i] = eventTopic{storageOwnerID: owner}
	}
	return s.watches.subscribe(topics...)
}

func (s *Store) WatchChannelOutbox(bindingID string) (<-chan struct{}, func()) {
	return s.watches.subscribe(eventTopic{channelBindingID: bindingID})
}

func (s *Store) NotifyStorageAfterCommit(tx *ent.Tx, owner string) {
	s.notifyAfterCommit(tx, eventTopic{storageOwnerID: owner})
	s.NotifyPageAfterCommit(tx, owner, "library")
}

func (s *Store) NotifyAccountActivityAfterCommit(tx *ent.Tx, accountID string) {
	s.notifyAfterCommit(tx, eventTopic{accountID: accountID})
}

func (s *Store) NotifyTimelineAfterCommit(tx *ent.Tx, conversationID string) {
	s.notifyAfterCommit(tx, eventTopic{conversationID: conversationID})
}

func (s *Store) NotifyChannelOutboxAfterCommit(tx *ent.Tx, bindingID string) {
	s.notifyAfterCommit(tx, eventTopic{channelBindingID: bindingID})
}

func (s *Store) notifyAfterCommit(tx *ent.Tx, topic eventTopic) {
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(ctx context.Context, tx *ent.Tx) error {
			if err := next.Commit(ctx, tx); err != nil {
				return err
			}
			s.watches.notify(topic)
			return nil
		})
	})
}

type TimelineEvent struct {
	ConversationID       string
	TurnID               string
	Kind                 string
	Body                 string
	CreatedAt            int64
	AfterMessageSequence *int64
}

func (s *Store) AppendTimeline(ctx context.Context, tx *ent.Tx, event TimelineEvent) (*ent.Event, error) {
	chat, err := s.LockConversation(ctx, tx, event.ConversationID)
	if err != nil {
		return nil, err
	}
	switch event.Kind {
	case "plan.changed", "question", "question.async", "question.answered", "question.canceled", "channel.interrupted", "channel.retry", "channel.confirmed":
		s.NotifyAccountActivityAfterCommit(tx, chat.AccountID)
	}
	row, err := tx.Event.Create().SetConversationID(event.ConversationID).SetTurnID(event.TurnID).
		SetNillableAfterMessageSequence(event.AfterMessageSequence).
		SetKind(event.Kind).SetBody(event.Body).SetCreatedAt(event.CreatedAt).Save(ctx)
	if err != nil {
		return nil, err
	}
	s.NotifyTimelineAfterCommit(tx, event.ConversationID)
	return row, nil
}

func (s *Store) AppendRequestChange(ctx context.Context, tx *ent.Tx, requestSequence int64) (*ent.RequestChange, error) {
	if _, err := s.LockRequestSettings(ctx, tx); err != nil {
		return nil, err
	}
	return tx.RequestChange.Create().SetRequestSequence(requestSequence).Save(ctx)
}
