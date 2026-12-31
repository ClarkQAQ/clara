package compaction

import (
	"context"
	"encoding/json"
	"fmt"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/pkg/core/prompt"
)

// A foreground run borrows the conversation's worker. Only the last borrower
// can retire it, after the final checkpoint and any outstanding summary.
type Summary struct {
	s    *Service
	id   string
	Work *prompt.BackgroundSummary
}

func (s *Service) BorrowSummary(id string) *Summary {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.summaries == nil {
		s.summaries = make(map[string]*Summary)
	}
	entry := &Summary{s: s, id: id}
	if previous := s.summaries[id]; previous != nil {
		entry.Work = previous.Work
	} else {
		entry.Work = prompt.ConversationBackground(id, nil)
	}
	s.summaries[id] = entry
	return entry
}

func (entry *Summary) Release() {
	s := entry.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.summaries[entry.id] != entry {
		return
	}
	done := entry.Work.Done()
	if done == nil || s.contextClosing {
		delete(s.summaries, entry.id)
		entry.Work.Close()
		return
	}
	s.contextWorkers.Go(func() {
		<-done
		s.mu.Lock()
		current := s.summaries[entry.id] == entry
		s.mu.Unlock()
		if current {
			if err := entry.Work.SaveReady(context.Background(), entry.save); err != nil {
				s.Log.Warn("background summary checkpoint failed", "conversation_id", entry.id, "error_type", fmt.Sprintf("%T", err))
			}
		}
		s.mu.Lock()
		if s.summaries[entry.id] == entry {
			delete(s.summaries, entry.id)
			entry.Work.Close()
		}
		s.mu.Unlock()
	})
}

// A late summary is an optional addition to the window. Do not advance the
// working-history revision or overwrite a foreground checkpoint.
func (entry *Summary) save(ctx context.Context, update func(json.RawMessage) json.RawMessage) error {
	return entry.s.DB.Write(ctx, func(tx *ent.Tx) error {
		row, err := tx.AgentContext.Query().Where(agentcontext.ConversationIDEQ(entry.id)).
			Select(agentcontext.FieldVersion, agentcontext.FieldPromptWindow).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		raw := update(row.PromptWindow)
		if raw == nil {
			return nil
		}
		_, err = tx.AgentContext.Update().Where(agentcontext.ConversationIDEQ(entry.id),
			agentcontext.VersionEQ(row.Version), agentcontext.PromptWindowEQ(row.PromptWindow)).SetPromptWindow(raw).Save(ctx)
		return err
	})
}
