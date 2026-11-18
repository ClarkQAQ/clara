package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"sync"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type conversationTopic struct {
	kind topicKind
	id   string
}

type topicKind uint8

const (
	accountTopic topicKind = iota
	activityTopic
	timelineTopic
)

type conversationChanges struct {
	mu        sync.Mutex
	listeners map[conversationTopic]map[chan struct{}]struct{}
}

func (c *conversationChanges) subscribe(topic conversationTopic, wake chan struct{}) {
	if c.listeners == nil {
		c.listeners = make(map[conversationTopic]map[chan struct{}]struct{})
	}
	listeners := c.listeners[topic]
	if listeners == nil {
		listeners = make(map[chan struct{}]struct{})
		c.listeners[topic] = listeners
	}
	listeners[wake] = struct{}{}
}

func (c *conversationChanges) unsubscribe(topic conversationTopic, wake chan struct{}) {
	listeners := c.listeners[topic]
	delete(listeners, wake)
	if len(listeners) == 0 {
		delete(c.listeners, topic)
	}
}

func (c *conversationChanges) notify(topic conversationTopic) {
	for wake := range c.listeners[topic] {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

type ConversationActivityWatch struct {
	Changes <-chan struct{}

	changes       *conversationChanges
	wake          chan struct{}
	account       string
	conversations map[string]struct{}
	closed        bool
}

func (s *Store) WatchConversationActivity(account string) *ConversationActivityWatch {
	c := &s.group.changes
	wake := make(chan struct{}, 1)
	c.mu.Lock()
	c.subscribe(conversationTopic{accountTopic, account}, wake)
	c.mu.Unlock()
	return &ConversationActivityWatch{Changes: wake, changes: c, wake: wake, account: account}
}

// SetConversations registers the visible conversations while the snapshot transaction
// still holds the SQLite write reservation, so activity cannot slip past registration.
func (w *ConversationActivityWatch) SetConversations(ids []string) {
	c := w.changes
	c.mu.Lock()
	defer c.mu.Unlock()
	if w.closed {
		return
	}
	next := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		next[id] = struct{}{}
		if _, exists := w.conversations[id]; !exists {
			c.subscribe(conversationTopic{activityTopic, id}, w.wake)
		}
	}
	for id := range w.conversations {
		if _, exists := next[id]; !exists {
			c.unsubscribe(conversationTopic{activityTopic, id}, w.wake)
		}
	}
	w.conversations = next
}

func (w *ConversationActivityWatch) Close() {
	c := w.changes
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unsubscribe(conversationTopic{accountTopic, w.account}, w.wake)
	for id := range w.conversations {
		c.unsubscribe(conversationTopic{activityTopic, id}, w.wake)
	}
	w.conversations = nil
	w.closed = true
}

func (s *Store) NotifyConversationActivity(account string) {
	c := &s.group.changes
	c.mu.Lock()
	defer c.mu.Unlock()
	c.notify(conversationTopic{accountTopic, account})
}

func (s *Store) WatchTimeline(conversation string) (<-chan struct{}, func()) {
	c := &s.group.changes
	wake := make(chan struct{}, 1)
	topic := conversationTopic{timelineTopic, conversation}
	c.mu.Lock()
	c.subscribe(topic, wake)
	c.mu.Unlock()
	return wake, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.unsubscribe(topic, wake)
	}
}

type conversationConnector struct {
	driver.Connector
	primary bool
	changes *conversationChanges
}

func (c conversationConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	hooks, ok := conn.(sqlite.HookRegisterer)
	if !ok {
		return nil, errors.Join(errors.New("SQLite connection does not expose change hooks"), conn.Close())
	}
	var pending map[conversationTopic]struct{}
	track := func(kind topicKind, value any) {
		id, ok := value.(string)
		if !ok || id == "" {
			return
		}
		if pending == nil {
			pending = make(map[conversationTopic]struct{})
		}
		pending[conversationTopic{kind, id}] = struct{}{}
	}
	hooks.RegisterPreUpdateHook(func(change sqlite.SQLitePreUpdateData) {
		if change.DatabaseName == string(Conversations) || c.primary && change.DatabaseName == "main" {
			trackConversationChange(change, track)
		}
	})
	hooks.RegisterCommitHook(func() int32 {
		if len(pending) != 0 {
			// Commit hooks run under the SQLite write lock. Woken readers take a
			// short transaction and see the committed state after that lock is released.
			c.changes.mu.Lock()
			for topic := range pending {
				c.changes.notify(topic)
			}
			c.changes.mu.Unlock()
			clear(pending)
		}
		return 0
	})
	hooks.RegisterRollbackHook(func() { clear(pending) })
	return conn, nil
}

func trackConversationChange(change sqlite.SQLitePreUpdateData, track func(topicKind, any)) {
	// The driver writes values back into the destination slice in SQLite column order.
	var row, previous [6]any
	read := change.New
	if change.Op == sqlite3.SQLITE_DELETE {
		read = change.Old
	}
	switch change.TableName {
	case "conversations":
		if read(row[:2]...) == nil {
			track(accountTopic, row[1])
			if change.Op == sqlite3.SQLITE_DELETE {
				track(timelineTopic, row[0])
			}
		}
	case "sidebar_versions":
		if read(row[:1]...) == nil {
			track(accountTopic, row[0])
		}
	case "sidebar_groups":
		if read(row[:2]...) == nil {
			track(accountTopic, row[1])
		}
	case "events":
		if change.Op == sqlite3.SQLITE_INSERT && read(row[:2]...) == nil {
			track(timelineTopic, row[1])
		}
	case "turns", "resident_runs":
		if read(row[:3]...) == nil && (change.Op != sqlite3.SQLITE_UPDATE ||
			change.Old(previous[:3]...) == nil && row[2] != previous[2]) {
			track(activityTopic, row[1])
		}
	case "messages":
		if read(row[:5]...) == nil && row[4] == "assistant" {
			track(activityTopic, row[2])
		}
	case "question_waits":
		if read(row[:]...) == nil && (change.Op != sqlite3.SQLITE_UPDATE ||
			change.Old(previous[:]...) == nil && synchronousQuestionPending(row) != synchronousQuestionPending(previous)) {
			track(activityTopic, row[2])
		}
	case "conversation_title_jobs":
		if read(row[:2]...) == nil && (change.Op != sqlite3.SQLITE_UPDATE ||
			change.Old(previous[:2]...) == nil && (row[1] == nil) != (previous[1] == nil)) {
			track(activityTopic, row[0])
		}
	}
}

func synchronousQuestionPending(row [6]any) bool {
	return row[4] == int64(0) && row[5] == int64(0)
}
