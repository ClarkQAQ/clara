package search

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/message"
	"clara/ent/cloud/predicate"
	chatlog "clara/internal/selected/chat/cloud/history"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/workspace"
	"entgo.io/ent/dialect/sql"
)

type ConversationSearch struct {
	Archived  *bool   `json:"archived,omitempty"`
	ProjectID *string `json:"project_id,omitempty"`
	Sort      string  `json:"sort,omitempty"`
	Query     string  `json:"query,omitempty"`
	Cursor    string  `json:"cursor,omitempty"`
	Limit     int     `json:"limit,omitempty" description:"Conversations per page. Defaults to 20 and caps at 50."`
}

type conversationSearchCursor struct {
	Key       string
	Rank      int
	UpdatedAt int64
	ID        string
}

type conversationMatch struct {
	ID          string   `sql:"id" json:"id"`
	OwnerID     string   `json:"owner_id,omitempty"`
	Archived    bool     `sql:"archived" json:"archived"`
	Locked      bool     `sql:"locked" json:"-"`
	ManualOrder int64    `sql:"manual_order" json:"-"`
	Kind        string   `sql:"kind" json:"kind,omitempty"`
	Actions     []string `json:"actions,omitempty"`
	CanSend     bool     `json:"can_send"`
	CanReply    bool     `json:"can_reply"`
	Title       string   `json:"title"`
	UpdatedAt   int64    `json:"updated_at"`
	Rank        int      `sql:"rank" json:"-"`
	Sequence    *int64   `sql:"sequence" json:"-"`
}

type ConversationSearchPage struct {
	Conversations []conversationMatch `json:"conversations"`
	NextCursor    string              `json:"next_cursor"`
}

func searchableMessage(term string) predicate.Message {
	return message.And(message.RoleIn("user", "assistant", "clara", "channel", "attachment"), messageSearchMatch(term))
}

func conversationTitleRank(title, term string) sql.Querier {
	escaped := searchEscape.Replace(term)
	return sql.ExprFunc(func(b *sql.Builder) {
		b.WriteString("CASE WHEN LOWER(").Ident(title).WriteString(") = LOWER(").Arg(term).WriteString(") THEN 3")
		b.WriteString(" WHEN LOWER(").Ident(title).WriteString(") LIKE LOWER(").Arg(escaped + "%").WriteString(") ESCAPE '!' THEN 2")
		b.WriteString(" WHEN LOWER(").Ident(title).WriteString(") LIKE LOWER(").Arg("%" + escaped + "%").WriteString(") ESCAPE '!' THEN 1 ELSE 0 END")
	})
}

func (in ConversationSearch) Page(ctx context.Context, tx *ent.Tx, account, exclude string, forModel bool, maxBytes int) (ConversationSearchPage, error) {
	page := ConversationSearchPage{Conversations: []conversationMatch{}}
	term := strings.TrimSpace(in.Query)
	if err := chatlog.CheckInputBytes(len(term), maxBytes, "search"); err != nil {
		return page, err
	}
	if term == "" && !forModel {
		return page, host.ErrInvalid
	}
	if forModel {
		if err := workspace.RequireSharedMemory(ctx, tx.Client(), account, exclude); err != nil {
			if ent.IsNotFound(err) {
				return page, nil
			}
			return page, err
		}
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if in.Sort != "" && in.Sort != "updated" && in.Sort != "manual" {
		return page, host.ErrInvalid
	}
	if !forModel {
		limit = min(limit, 50)
	}
	filters, _ := json.Marshal([]any{in.Archived, in.ProjectID, in.Sort})
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(account+"\x00"+term+"\x00"+exclude+string(filters))))
	var after conversationSearchCursor
	if in.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(in.Cursor)
		if err != nil || json.Unmarshal(raw, &after) != nil || after.Key != key || after.ID == "" || after.Rank < 0 || after.Rank > 3 {
			return page, fmt.Errorf("%w: use next_cursor from the same conversation search", host.ErrInvalid)
		}
	}
	err := tx.Conversation.Query().Modify(func(sel *sql.Selector) {
		dialect := sql.Dialect(sel.Dialect())
		chats := dialect.Table(conversation.Table)
		ranked := dialect.Select(chats.Columns(conversation.FieldID, conversation.FieldTitle, conversation.FieldUpdatedAt, conversation.FieldArchived, conversation.FieldLocked, conversation.FieldManualOrder, conversation.FieldKind)...).
			From(chats).Where(sql.EQ(chats.C(conversation.FieldAccountID), account)).
			Where(sql.IsFalse(chats.C(conversation.FieldTemporary))).As("ranked")
		if exclude != "" {
			ranked.Where(sql.NEQ(chats.C(conversation.FieldID), exclude))
		}
		if in.Archived != nil {
			ranked.Where(sql.EQ(chats.C(conversation.FieldArchived), *in.Archived))
		}
		if in.ProjectID != nil {
			ranked.Where(sql.EQ(chats.C(conversation.FieldGroupID), *in.ProjectID))
		}
		if term == "" {
			ranked.AppendSelectExprAs(sql.Raw("0"), "rank")
		} else {
			// Use the (conversation_id, sequence) index to select one match per chat before paging.
			messages := dialect.Table(message.Table)
			latest := dialect.Select(messages.C(message.FieldID)).From(messages).
				Where(sql.ColumnsEQ(messages.C(message.FieldConversationID), chats.C(conversation.FieldID))).
				OrderBy(sql.Desc(messages.C(message.FieldID))).Limit(1)
			searchableMessage(term)(latest)
			if forModel {
				visibleSearchAttachment()(latest)
			}
			ranked.AppendSelectExprAs(conversationTitleRank(chats.C(conversation.FieldTitle), term), "rank").
				AppendSelectExprAs(latest, message.FieldID)
			sel.Where(sql.Or(sql.GT(ranked.C("rank"), 0), sql.NotNull(ranked.C(message.FieldID))))
		}
		order := ranked.Columns("rank", conversation.FieldUpdatedAt, conversation.FieldID)
		sel.From(ranked).Select().Limit(limit)
		if limit+1 > limit {
			sel.Limit(limit + 1)
		}
		if in.Sort == "manual" {
			cols := ranked.Columns(conversation.FieldManualOrder, conversation.FieldID)
			sel.OrderBy(cols...)
			if after.ID != "" {
				sel.Where(sql.CompositeGT(cols, after.UpdatedAt, after.ID))
			}
			return
		}
		if in.Sort == "updated" {
			sel.OrderBy(sql.Desc(order[1]), sql.Desc(order[2]))
			if after.ID != "" {
				sel.Where(sql.CompositeLT(order[1:], after.UpdatedAt, after.ID))
			}
			return
		}
		sel.OrderBy(sql.Desc(order[0]), sql.Desc(order[1]), sql.Desc(order[2]))
		if after.ID != "" {
			sel.Where(sql.CompositeLT(order, after.Rank, after.UpdatedAt, after.ID))
		}
	}).Scan(ctx, &page.Conversations)
	if err != nil {
		return page, err
	}
	if len(page.Conversations) > limit {
		page.Conversations = page.Conversations[:limit]
		last := page.Conversations[limit-1]
		if in.Sort == "manual" {
			last.UpdatedAt = last.ManualOrder
		}
		raw, _ := json.Marshal(conversationSearchCursor{Key: key, Rank: last.Rank, UpdatedAt: last.UpdatedAt, ID: last.ID})
		page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	if forModel {
		for i := range page.Conversations {
			item := &page.Conversations[i]
			item.OwnerID = item.ID
			item.Actions = []string{"config", "answer"}
			if item.Archived {
				item.Actions = append(item.Actions, "archive")
			} else if !item.Locked {
				item.CanSend, item.CanReply = true, true
				item.Actions = append(item.Actions, "send", "stop", "queue")
				if item.Kind == string(conversation.KindOrdinary) {
					item.Actions = append(item.Actions, "configure", "archive", "remove")
				}
			}
		}
	}
	return page, nil
}

// SearchConversations returns one result per conversation, with its latest matching message when present.
func (s *Service) Conversations(ctx context.Context, account, exclude string, in ConversationSearch) ([]SearchHit, string, error) {
	var hits []SearchHit
	var next string
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		page, err := in.Page(ctx, tx, account, exclude, false, s.Blobs.Limits().SearchBytes)
		if err != nil {
			return err
		}
		matches := page.Conversations
		next = page.NextCursor
		ids := make([]int64, 0, len(matches))
		positions := make(map[int64]int)
		hits = make([]SearchHit, len(matches))
		for i, match := range matches {
			hits[i] = SearchHit{ConversationID: match.ID, Title: match.Title}
			if match.Sequence != nil {
				ids = append(ids, *match.Sequence)
				positions[*match.Sequence] = i
			}
		}
		if len(ids) == 0 {
			return nil
		}
		rows, err := tx.Message.Query().Where(message.IDIn(ids...)).All(ctx)
		if err != nil {
			return err
		}
		if err := chatlog.RestoreComposerContent(ctx, tx.Client(), rows); err != nil {
			return err
		}
		for _, row := range rows {
			i := positions[row.ID]
			hits[i], err = messageSearchHit(row, matches[i].Title)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return hits, next, nil
}
