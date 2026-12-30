package terminals

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/hostedterminal"
	"clara/ent/cloud/terminalsession"
	runevents "clara/internal/agent/events"
	"clara/internal/agent/host"
	terminaltools "clara/internal/agent/tools/terminal"
	turnstate "clara/internal/agent/turn"
	"clara/internal/agentfs"
	"clara/pkg/tool/terminal"
)

type registry struct {
	mu      sync.Mutex
	cleanup sync.Mutex
	items   map[string]*conversationTerminals
}

type conversationTerminals struct {
	manager *terminal.Manager
	cwd     atomic.Value
}

func (s *Service) ForConversation(ctx context.Context, j turnstate.Job, cwd func() string) (*terminal.Manager, error) {
	sessions := &s.terminals
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	if sessions.items == nil {
		sessions.items = make(map[string]*conversationTerminals)
	}
	if current := sessions.items[j.Conversation]; current != nil {
		if cwd != nil {
			current.cwd.Store(cwd)
		}
		return current.manager, nil
	}
	state, err := s.DB.TerminalSession.Get(ctx, j.Conversation)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	entry := &conversationTerminals{}
	if cwd == nil {
		cwd = func() string { return agentfs.WorkspaceCwd(j.Cwd, turnstate.WorkspaceRoot(j.Project)) }
	}
	entry.cwd.Store(cwd)
	backend := terminaltools.Terminals{Account: j.Account, Root: turnstate.WorkspaceRoot(j.Project), Cwd: func() string { return entry.cwd.Load().(func() string)() }}
	if j.RemoteWorkspaceAllowed() {
		backend.Devices = s.Devices
	}
	var indexed map[string]terminal.Listing
	entry.manager = terminal.NewHostedManager(backend.Exchange, func(data []byte, windows map[string]terminal.Listing) error {
		write := context.Background()
		err := s.DB.Write(write, func(tx *ent.Tx) error {
			chat, err := s.DB.LockConversation(write, tx, j.Conversation)
			if err != nil {
				return err
			}
			if chat.Archived {
				return host.ErrArchived
			}
			if indexed == nil || !maps.Equal(indexed, windows) {
				if err := indexWindows(write, tx, j, entry.cwd.Load().(func() string)(), windows); err != nil {
					return err
				}
			}
			return tx.TerminalSession.Create().SetID(j.Conversation).SetConversationID(j.Conversation).SetState(data).OnConflictColumns(terminalsession.FieldID).UpdateNewValues().Exec(write)
		})
		if err == nil {
			indexed = windows
		}
		return err
	})
	entry.manager.SetValidateOpen(backend.ValidateOpen)
	entry.manager.SetCurrentDirectory(backend.Cwd)
	if state != nil {
		if err := entry.manager.Restore(state.State); err != nil {
			return nil, errors.Join(err, entry.manager.Close())
		}
	}
	sessions.items[j.Conversation] = entry
	return entry.manager, nil
}

func (s *Service) Action(ctx context.Context, account, conversation, actor string, input json.RawMessage) (json.RawMessage, error) {
	chat, err := runevents.OwnedConversation(ctx, s.DB.Client, account, conversation)
	if err != nil {
		return nil, err
	}
	if chat.Locked {
		return nil, host.ErrLocked
	}
	if chat.Archived {
		return nil, host.ErrArchived
	}
	if !json.Valid(input) {
		return nil, host.ErrInvalid
	}
	project, err := turnstate.ReadProject(ctx, s.DB.Client, account, chat.GroupID)
	if err != nil {
		return nil, err
	}
	manager, err := s.ForConversation(ctx, turnstate.Job{
		Identity:  turnstate.Identity{Account: account, Conversation: conversation, Kind: string(chat.Kind)},
		Cwd:       chat.Cwd,
		Resources: turnstate.Resources{Project: project},
	}, nil)
	if err != nil {
		return nil, err
	}
	return manager.Action(ctx, "view/"+actor, false, input)
}

func (s *Service) Shutdown() {
	s.terminals.mu.Lock()
	items := s.terminals.items
	s.terminals.items = nil
	s.terminals.mu.Unlock()
	for _, v := range items {
		if err := v.manager.Close(); err != nil {
			s.Log.Error("detach terminals", "error", err)
		}
	}
}

func (s *Service) Destroy(ctx context.Context, account, conversation string) {
	s.terminals.mu.Lock()
	v := s.terminals.items[conversation]
	delete(s.terminals.items, conversation)
	s.terminals.mu.Unlock()
	if v != nil {
		if err := v.manager.Forget(); err != nil {
			s.Log.Error("close terminals", "error", err)
		}
	}
	s.CleanupTerminals(ctx, account)
}

// Store only host routing data alongside the session. The full checkpoint may
// be large and is deleted together with the conversation.
func indexWindows(ctx context.Context, tx *ent.Tx, j turnstate.Job, cwd string, windows map[string]terminal.Listing) error {
	if _, err := tx.HostedTerminal.Delete().Where(hostedterminal.ConversationIDEQ(j.Conversation)).Exec(ctx); err != nil {
		return err
	}
	for _, w := range windows {
		target, err := agentfs.ResolveWorkspace(w.Cwd, cwd, turnstate.WorkspaceRoot(j.Project))
		if err != nil {
			return err
		}
		if target.Scheme == "sftp" {
			target.Scheme = "ssh"
		}
		err = tx.HostedTerminal.Create().SetID(w.ID).SetConversationID(j.Conversation).SetAccountID(j.Account).
			SetScheme(target.Scheme).SetAlias(target.Alias).SetName(w.Name).SetNumber(w.Number).SetStatus(w.Status).Exec(ctx)
		if err != nil {
			return err
		}
	}
	return nil
}

// Remove private session content in the same transaction as the chat change.
// An offline device can acknowledge the close after the chat is gone.
func RetireWindows(ctx context.Context, tx *ent.Tx, id string) error {
	if _, err := tx.HostedTerminal.Update().Where(hostedterminal.ConversationIDEQ(id)).
		ClearConversationID().SetName("").SetStatus("closing").Save(ctx); err != nil {
		return err
	}
	_, err := tx.TerminalSession.Delete().Where(terminalsession.IDEQ(id)).Exec(ctx)
	return err
}

func (s *Service) List(ctx context.Context, account string) ([]*ent.HostedTerminal, error) {
	return s.DB.HostedTerminal.Query().Where(hostedterminal.AccountIDEQ(account)).
		WithConversation(func(q *ent.ConversationQuery) { q.Select(conversation.FieldTitle, conversation.FieldLocked) }).
		Order(hostedterminal.ByScheme(), hostedterminal.ByAlias(), hostedterminal.ByConversationID(), hostedterminal.ByNumber(), hostedterminal.ByID()).All(ctx)
}

func (s *Service) Close(ctx context.Context, account, id string) error {
	w, err := s.DB.HostedTerminal.Query().Where(hostedterminal.AccountIDEQ(account), hostedterminal.IDEQ(id)).Only(ctx)
	if err != nil {
		return err
	}
	if w.ConversationID == "" {
		return s.finishWindow(ctx, w)
	}
	action, _ := json.Marshal(map[string]string{"op": "close", "window": w.ID})
	_, err = s.Action(ctx, account, w.ConversationID, "settings", action)
	return err
}

func (s *Service) finishWindow(ctx context.Context, w *ent.HostedTerminal) error {
	req := terminal.Request{Op: "close", ID: w.ID}
	var err error
	switch w.Scheme {
	case "container":
		if s.Devices.Containers != nil {
			_, err = s.Devices.Containers.Terminal(ctx, w.AccountID, w.Alias, req)
		}
	case "device":
		_, err = s.Devices.DesktopTerminal(ctx, w.AccountID, w.Alias, req)
	case "ssh":
		_, err = s.Devices.SSHTerminal(ctx, w.AccountID, w.Alias, req)
	case "local":
		// Legacy local windows have no backing process.
	default:
		return host.ErrInvalid
	}
	if err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		_, err := tx.HostedTerminal.Delete().Where(hostedterminal.IDEQ(w.ID), hostedterminal.ConversationIDIsNil()).Exec(ctx)
		return err
	})
}

func (s *Service) CleanupTerminals(ctx context.Context, account string) {
	if !s.terminals.cleanup.TryLock() {
		return
	}
	defer s.terminals.cleanup.Unlock()
	query := s.DB.HostedTerminal.Query().Where(hostedterminal.ConversationIDIsNil())
	if account != "" {
		query.Where(hostedterminal.AccountIDEQ(account))
	}
	windows, err := query.All(ctx)
	if err != nil && ctx.Err() == nil {
		s.Log.ErrorContext(ctx, "read pending terminal closures", "error", err)
	}
	for _, w := range windows {
		if ctx.Err() != nil {
			return
		}
		if err := s.finishWindow(ctx, w); err != nil && ctx.Err() == nil {
			s.Log.DebugContext(ctx, "terminal close pending", "terminal", w.ID, "error", err)
		}
	}
}

func (s *Service) RetryClosures(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		s.CleanupTerminals(ctx, "")
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
