package entstore

import (
	"context"
	"sync"

	"clara-cloud/ent"
	"clara-cloud/ent/conversation"
	"clara-cloud/ent/requestsetting"
	"entgo.io/ent/dialect"
)

type eventTopic struct {
	accountID      string
	conversationID string
}

type eventWatches struct {
	mu        sync.Mutex
	listeners map[eventTopic]map[chan struct{}]struct{}
}

func (w *eventWatches) subscribe(topic eventTopic) (<-chan struct{}, func()) {
	wake := make(chan struct{}, 1)
	w.mu.Lock()
	if w.listeners == nil {
		w.listeners = make(map[eventTopic]map[chan struct{}]struct{})
	}
	if w.listeners[topic] == nil {
		w.listeners[topic] = make(map[chan struct{}]struct{})
	}
	w.listeners[topic][wake] = struct{}{}
	w.mu.Unlock()

	return wake, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		listeners := w.listeners[topic]
		delete(listeners, wake)
		if len(listeners) == 0 {
			delete(w.listeners, topic)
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

func (s *Store) WatchAccountActivity(accountID string) (<-chan struct{}, func()) {
	return s.watches.subscribe(eventTopic{accountID: accountID})
}

func (s *Store) WatchTimeline(conversationID string) (<-chan struct{}, func()) {
	return s.watches.subscribe(eventTopic{conversationID: conversationID})
}

func (s *Store) NotifyAccountActivityAfterCommit(tx *ent.Tx, accountID string) {
	s.notifyAfterCommit(tx, eventTopic{accountID: accountID})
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
	ConversationID string
	TurnID         string
	Kind           string
	Body           string
	CreatedAt      int64
}

func (s *Store) AppendTimeline(ctx context.Context, tx *ent.Tx, event TimelineEvent) (*ent.Event, error) {
	owner := tx.Conversation.Query().Where(conversation.IDEQ(event.ConversationID))
	if s.dialect == dialect.Postgres {
		owner.ForUpdate()
	}
	if _, err := owner.Select(conversation.FieldID).Only(ctx); err != nil {
		return nil, err
	}
	row, err := tx.Event.Create().SetConversationID(event.ConversationID).SetTurnID(event.TurnID).
		SetKind(event.Kind).SetBody(event.Body).SetCreatedAt(event.CreatedAt).Save(ctx)
	if err != nil {
		return nil, err
	}
	s.notifyAfterCommit(tx, eventTopic{conversationID: event.ConversationID})
	return row, nil
}

func (s *Store) AppendRequestChange(ctx context.Context, tx *ent.Tx, requestSequence int64) (*ent.RequestChange, error) {
	settings := tx.RequestSetting.Query().Where(requestsetting.IDEQ(1))
	if s.dialect == dialect.Postgres {
		settings.ForUpdate()
	}
	if _, err := settings.Select(requestsetting.FieldID).Only(ctx); err != nil {
		return nil, err
	}
	return tx.RequestChange.Create().SetRequestSequence(requestSequence).Save(ctx)
}
