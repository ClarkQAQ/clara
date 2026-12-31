package knowledge

import (
	"context"
	"errors"
	"io/fs"

	ent "clara/ent/cloud"
	"clara/ent/cloud/run"
	"clara/ent/cloud/turninput"
	runevents "clara/internal/selected/chat/cloud/events"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
	"clara/internal/selected/knowledge/cloud"
)

func (s *Service) ValidateKnowledgeReferences(ctx context.Context, client *ent.Client, account string, refs []chatlog.KnowledgeReference) error {
	if len(refs) == 0 {
		return nil
	}
	seen := make(map[chatlog.KnowledgeReference]bool, len(refs))
	for _, ref := range refs {
		if !chatlog.KnowledgeReferenceWellFormed(ref) || seen[ref] {
			return host.ErrInvalid
		}
		seen[ref] = true
		if ref.Record != "" {
			if _, _, err := ref.ResolveRecord(ctx, client, account); err != nil {
				return err
			}
			continue
		}
		if s.Knowledge == nil {
			return host.ErrInvalid
		}
		if err := s.Knowledge.AuthorizeReference(ctx, client, account, ref.PageID, false); err != nil {
			return err
		}
	}
	return nil
}

type RecordContext struct {
	Message string `json:"message"`
	Text    string `json:"text"`
}

type KnowledgeAccess struct {
	Enabled  bool
	Writable bool
	Sources  []knowledge.Reference
	Records  []RecordContext
	context  *chatlog.KnowledgeReference
}

func UnavailableKnowledge(err error) bool {
	return ent.IsNotFound(err) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission)
}

func (s *Service) ActiveKnowledgeAccess(ctx context.Context, j turnstate.Job) (access KnowledgeAccess, err error) {
	if s.Knowledge == nil && !chatlog.HasRecordContexts() {
		return access, nil
	}
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		client := tx.Client()
		if err := knowledge.AuthorizeAccount(ctx, client, j.Account); err != nil {
			return err
		}
		chat, err := runevents.OwnedConversation(ctx, client, j.Account, j.Conversation)
		if err != nil {
			return err
		}
		access.Enabled, access.Writable = s.Knowledge != nil, s.Knowledge != nil && !j.InPlanMode()
		var references []chatlog.KnowledgeReference
		rows, err := client.TurnInput.Query().Where(turninput.TurnIDEQ(j.Turn), turninput.DeliveredEQ(true),
			turninput.HasRunWith(run.ConversationIDEQ(j.Conversation))).WithMessage().Order(ent.Desc(turninput.FieldID)).All(ctx)
		if err != nil {
			return err
		}
		resolve := func(ref chatlog.KnowledgeReference, key string) error {
			_, text, err := ref.ResolveRecord(ctx, client, j.Account)
			if err != nil {
				return err
			}
			access.Records = append(access.Records, RecordContext{Message: key, Text: text})
			return nil
		}
		for i, row := range rows {
			msg := row.Edges.Message
			frozen, err := chatlog.DecodeKnowledgeContext(msg.KnowledgeContext)
			if err != nil {
				return err
			}
			if frozen != nil && frozen.Record != "" {
				if err := resolve(*frozen, msg.Key); err != nil {
					return err
				}
			} else if i == 0 {
				access.context = frozen
			}
			selected, err := chatlog.DecodeKnowledgeReferences(msg.KnowledgeReferences)
			if err != nil {
				return err
			}
			for _, ref := range selected {
				if ref.Record != "" {
					if err := resolve(ref, msg.Key); err != nil {
						return err
					}
				} else {
					references = append(references, ref)
				}
			}
		}
		if len(rows) == 0 {
			access.context, err = chatlog.ConversationKnowledgeContext(chat)
			if err != nil {
				return err
			}
		}
		if access.context != nil && access.context.Record != "" && j.Turn != "" {
			// A pending turn has no delivered inputs yet. Its messages carry their own snapshots.
			access.context = nil
		}
		if access.context != nil && access.context.Record != "" {
			if err := resolve(*access.context, ""); err != nil {
				return err
			}
			access.context = nil
		}
		if access.context != nil {
			references = append([]chatlog.KnowledgeReference{*access.context}, references...)
		}
		if s.Knowledge == nil {
			return nil
		}
		seen := make(map[chatlog.KnowledgeReference]bool)
		for _, ref := range references {
			if seen[ref] {
				continue
			}
			seen[ref] = true
			if err := s.Knowledge.AuthorizeReference(ctx, client, j.Account, ref.PageID, false); err != nil {
				if UnavailableKnowledge(err) {
					continue
				}
				return err
			}
			access.Sources = append(access.Sources, knowledge.Reference{PageID: ref.PageID})
		}
		return nil
	})
	return access, err
}

func KnowledgePageURL(pageID string) string {
	return "/pages/" + pageID
}
