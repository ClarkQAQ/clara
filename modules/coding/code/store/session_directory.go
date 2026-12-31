package code

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	ent "clara/ent/code"
	"clara/ent/code/session"
	"clara/ent/code/sessiondelivery"
	"clara/ent/code/sessionturn"
	"clara/ent/code/turn"
	sessiontool "clara/pkg/tool/session"
	"clara/pkg/util/errs"
)

type SessionSummary struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Project   string   `json:"project_id"`
	Cwd       string   `json:"cwd"`
	Archived  bool     `json:"archived"`
	UpdatedAt int64    `json:"updated_at"`
	Actions   []string `json:"actions"`
	CanSend   bool     `json:"can_send"`
	CanReply  bool     `json:"can_reply"`
}

func (m Meta) Summary() SessionSummary {
	title := m.Title
	if title == "" {
		title = m.FirstPrompt
	}
	actions := []string{"config", "answer", "archive"}
	if !m.Archived {
		actions = append(actions, "configure", "send", "queue", "stop", "remove")
	}
	return SessionSummary{
		ID: m.ID, Title: title, Project: m.Project, Cwd: m.Cwd, Archived: m.Archived,
		UpdatedAt: m.Updated.UnixMilli(), Actions: actions, CanSend: !m.Archived, CanReply: !m.Archived,
	}
}

type SessionPage struct {
	Conversations []SessionSummary `json:"conversations"`
	NextCursor    string           `json:"next_cursor,omitempty"`
}

func FindSessions(ctx context.Context, home, current string, in sessiontool.Input) (SessionPage, error) {
	page := SessionPage{Conversations: []SessionSummary{}}
	db, err := openDatabase(ctx, home, false)
	if errors.Is(err, os.ErrNotExist) {
		return page, nil
	}
	if err != nil {
		return page, err
	}
	defer db.Close()
	if in.Sort == "manual" {
		return page, errors.New("manual order is only available in Cloud")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = SessionPageSize
	}
	var after struct{ Updated, ID string }
	if in.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(in.Cursor)
		if err != nil || json.Unmarshal(raw, &after) != nil || !ValidID(after.ID) || after.Updated == "" {
			return page, errs.New(errs.CodeInvalidArgument, "invalid session cursor")
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT s.metadata FROM sessions s
 WHERE s.id != ?1 AND (?2 IS NULL OR s.project=?2)
  AND (?3 IS NULL OR coalesce(json_extract(CAST(s.metadata AS TEXT),'$.Archived'),0)=?3)
  AND (?4='' OR s.updated_key<?4 OR (s.updated_key=?4 AND s.id>?5))
  AND (?6='' OR instr(lower(json_extract(CAST(s.metadata AS TEXT),'$.Title')),lower(?6))>0
   OR instr(lower(json_extract(CAST(s.metadata AS TEXT),'$.FirstPrompt')),lower(?6))>0
   OR EXISTS (SELECT 1 FROM session_turns st JOIN transcript_messages m ON m.turn_id=st.turn_id
    WHERE st.session_id=s.id AND (instr(lower(m.body),lower(?6))>0
      OR EXISTS (SELECT 1 FROM json_each(m.attachments) a WHERE instr(lower(json_extract(a.value,'$.filename')),lower(?6))>0))))
 ORDER BY s.updated_key DESC,s.id`, current, in.ProjectID, in.Archived, after.Updated, after.ID, strings.TrimSpace(in.Query))
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Conversations) == limit {
			raw, _ := json.Marshal(after)
			page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return page, err
		}
		meta, err := decodeMeta(raw)
		if err != nil {
			return page, err
		}
		page.Conversations = append(page.Conversations, meta.Summary())
		after.ID, after.Updated = meta.ID, meta.Updated.UTC().Format(updatedKey)
	}
	return page, rows.Err()
}

// SessionSnapshot reads the target without opening a writer or resuming any tools.
type SessionSnapshot struct {
	Meta
	ActiveRun string
	Pending   []PendingQuestion
}

func InspectSession(ctx context.Context, home, target string) (SessionSnapshot, error) {
	var view SessionSnapshot
	db, err := openDatabase(ctx, home, false)
	if err != nil {
		return view, err
	}
	defer db.Close()
	row, err := db.Session.Query().Where(session.IDEQ(target)).Select(session.FieldMetadata, session.FieldCheckpoint).Only(ctx)
	if ent.IsNotFound(err) {
		return view, errs.ErrNotFound
	}
	if err != nil {
		return view, err
	}
	view.Meta, err = decodeMeta(row.Metadata)
	if err != nil {
		return view, err
	}
	var saved struct {
		State     struct{ ActiveRun string }
		Questions []PendingQuestion
	}
	if err = json.Unmarshal(row.Checkpoint, &saved); err != nil {
		return view, err
	}
	view.Pending = saved.Questions
	view.ActiveRun = saved.State.ActiveRun
	return view, nil
}

func (s *Store) ConfigureSession(title, project, cwd string, archived *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	if next.Active != nil {
		return errs.ErrBusy
	}
	if title != "" {
		next.Meta.Title = title
	}
	if cwd != "" {
		next.Meta.Project = project
		next.Meta.Cwd = cwd
	}
	if archived != nil {
		next.Meta.Archived = *archived
	}
	return s.commit(next)
}

func (s *Store) DeleteSession(ctx context.Context, request string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Active != nil || s.data.Meta.Archived {
		return errs.ErrConflict
	}
	target := s.data.Meta.ID
	return transact(ctx, s.db, func(tx *ent.Tx) error {
		if _, err := tx.SessionTurn.Delete().Where(sessionturn.SessionIDEQ(target)).Exec(ctx); err != nil {
			return err
		}
		// Forked histories share turns. Remove only records no longer in use.
		for _, key := range s.data.Turns {
			if _, err := tx.Turn.Delete().Where(turn.IDEQ(key), turn.Not(turn.HasSessions())).Exec(ctx); err != nil {
				return err
			}
		}
		if _, err := tx.SessionDelivery.Delete().Where(sessiondelivery.RequestIDNEQ(request), sessiondelivery.Or(sessiondelivery.TargetEQ(target), sessiondelivery.SourceEQ(target))).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Session.DeleteOneID(target).Exec(ctx); err != nil {
			return fmt.Errorf("delete session: %w", err)
		}
		return nil
	})
}
