package code

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"unicode/utf8"

	ent "clara/ent/code"
	"clara/pkg/appwire"
	"clara/pkg/util/errs"
)

const (
	searchPageSize   = 20
	messagePageChars = 8192
)

type messageScope struct {
	home, project, sessionID, active string
	db                               *ent.Client
}

func (s *Store) messageScope() messageScope {
	s.mu.Lock()
	defer s.mu.Unlock()
	scope := messageScope{home: s.home, project: s.data.Meta.Project, sessionID: s.data.Meta.ID, db: s.db}
	if s.data.Active != nil {
		scope.active = s.data.Active.ID
	}
	return scope
}

// A running turn joins session_turns only when it finishes. Its committed
// messages are also available to the agent dispatching work from this turn.
const messageLinks = `WITH links AS (
 SELECT st.session_id, st.turn_id, st.position
 FROM session_turns st JOIN sessions s ON s.id = st.session_id
 WHERE s.project = ?1 AND (?2 = '' OR st.session_id = ?2)
 UNION ALL
 SELECT ?3, ?4, 9223372036854775807
 WHERE ?4 <> '' AND (?2 = '' OR ?2 = ?3) AND NOT EXISTS
   (SELECT 1 FROM session_turns WHERE session_id = ?3 AND turn_id = ?4)
) `

func (s messageScope) args(sessionID string, extra ...any) []any {
	return append([]any{s.project, sessionID, s.sessionID, s.active}, extra...)
}

func (s messageScope) close(db *ent.Client) error {
	if s.db == nil {
		return db.Close()
	}
	return nil
}

// Import only missing rows and never restore historical model windows or media.
func (s messageScope) open(ctx context.Context, sessionID string) (*ent.Client, error) {
	db := s.db
	if db == nil {
		var err error
		db, err = openDatabase(ctx, s.home, false)
		if err != nil {
			return nil, err
		}
	}
	rows, err := db.QueryContext(ctx, messageLinks+`
 SELECT DISTINCT l.turn_id FROM links l JOIN turns t ON t.id=l.turn_id
 WHERE t.transcript IS NOT NULL AND NOT EXISTS
   (SELECT 1 FROM transcript_messages m WHERE m.turn_id=l.turn_id)`, s.args(sessionID)...)
	if err != nil {
		return nil, errors.Join(err, s.close(db))
	}
	var missing []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			break
		}
		missing = append(missing, id)
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return nil, errors.Join(err, s.close(db))
	}
	for _, id := range missing {
		if err = transact(ctx, db, func(tx *ent.Tx) error { return importTranscript(ctx, tx, id) }); err != nil {
			return nil, errors.Join(err, s.close(db))
		}
	}
	return db, nil
}

func Search(ctx context.Context, home, project, sessionID string, query appwire.SearchQuery) (appwire.SearchPage, error) {
	return (messageScope{home: home, project: project, sessionID: sessionID}).search(ctx, query)
}

func (s *Store) Search(ctx context.Context, query appwire.SearchQuery) (appwire.SearchPage, error) {
	return s.messageScope().search(ctx, query)
}

func (s messageScope) search(ctx context.Context, query appwire.SearchQuery) (appwire.SearchPage, error) {
	out := appwire.SearchPage{Matches: make([]appwire.SearchMatch, 0)}
	query.Query = strings.TrimSpace(query.Query)
	if query.Query == "" || utf8.RuneCountInString(query.Query) > 1024 {
		return out, errs.New(errs.CodeInvalidArgument, "search text must contain 1 to 1024 characters")
	}
	sessionID := s.sessionID
	switch query.Scope {
	case "", "current":
		if !ValidID(sessionID) {
			return out, errs.ErrNotFound
		}
	case "project":
		sessionID = ""
	default:
		return out, errs.New(errs.CodeInvalidArgument, "search scope must be current or project")
	}
	var cursor appwire.MessagePosition
	if query.Cursor != nil {
		cursor.SessionID, cursor.TurnID = query.Cursor.SessionID, query.Cursor.TurnID
		if query.Occurrences || !ValidID(cursor.SessionID) || !validRunID(cursor.TurnID) {
			return out, errs.New(errs.CodeInvalidArgument, "invalid search cursor")
		}
	}
	if query.After != nil {
		cursor = *query.After
		if query.Cursor != nil || !validPosition(cursor) {
			return out, errs.New(errs.CodeInvalidArgument, "invalid occurrence cursor")
		}
		query.Occurrences = true
	}

	db, err := s.open(ctx, sessionID)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer s.close(db)
	unknown, err := db.QueryContext(ctx, messageLinks+`SELECT 1 FROM links l JOIN transcript_messages m ON m.turn_id=l.turn_id WHERE m.coverage IN ('unknown','truncated') LIMIT 1`, s.args(sessionID)...)
	if err != nil {
		return out, err
	}
	out.IncompleteHistory = unknown.Next()
	if err = errors.Join(unknown.Err(), unknown.Close()); err != nil {
		return out, err
	}

	rows, err := db.QueryContext(ctx, messageLinks+`
, matching AS (
 SELECT l.session_id,l.turn_id,min(m.id) AS id
 FROM links l JOIN transcript_messages m ON m.turn_id=l.turn_id
 WHERE instr(m.body,?5)>0 AND
 (?6='' OR l.turn_id<?6 OR (l.turn_id=?6 AND (l.session_id>?7 OR
  (l.session_id=?7 AND ?8>0 AND m.id>=?8))))
 GROUP BY l.turn_id,l.session_id,CASE WHEN ?9 THEN m.id ELSE 0 END
 ORDER BY l.turn_id DESC,l.session_id,id LIMIT ?10
)
 SELECT h.session_id,h.turn_id,m.id,m.role,m.coverage,m.body
 FROM matching h JOIN transcript_messages m ON m.id=h.id
 ORDER BY h.turn_id DESC,h.session_id,h.id`,
		// Leave room for a partially consumed cursor row and one lookahead.
		s.args(sessionID, query.Query, cursor.TurnID, cursor.SessionID, cursor.Sequence, query.Occurrences, searchPageSize+2)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var hit appwire.SearchMatch
		var text string
		if err := rows.Scan(&hit.SessionID, &hit.TurnID, &hit.Sequence, &hit.Role, &hit.Coverage, &text); err != nil {
			return out, err
		}
		chars := []rune(text)
		start := 0
		if hit.Sequence == cursor.Sequence && hit.SessionID == cursor.SessionID {
			if cursor.Offset >= len(chars) {
				return out, errs.New(errs.CodeInvalidArgument, "invalid character offset")
			}
			start = cursor.Offset + 1
			text = string(chars[start:])
		}
		for {
			before, _, found := strings.Cut(text, query.Query)
			if !found {
				break
			}
			if len(out.Matches) == searchPageSize {
				last := out.Matches[len(out.Matches)-1]
				if query.Occurrences {
					out.NextOccurrence = new(last.Position())
				} else {
					out.Next = &appwire.SearchCursor{SessionID: last.SessionID, TurnID: last.TurnID}
				}
				return out, nil
			}
			hit.Offset = start + utf8.RuneCountInString(before)
			end := hit.Offset + utf8.RuneCountInString(query.Query)
			snippet := string(chars[max(0, hit.Offset-60):min(len(chars), end+60)])
			hit.Snippet = strings.Join(strings.Fields(snippet), " ")
			out.Matches = append(out.Matches, hit)
			if !query.Occurrences {
				break
			}
			_, size := utf8.DecodeRuneInString(query.Query)
			text = text[len(before)+size:]
			start = hit.Offset + 1
		}
	}
	return out, rows.Err()
}

func validPosition(p appwire.MessagePosition) bool {
	return ValidID(p.SessionID) && validRunID(p.TurnID) && p.Sequence > 0 && p.Offset >= 0
}

func (s *Store) ReadMessages(ctx context.Context, query appwire.MessageQuery) (appwire.MessagePage, error) {
	scope := s.messageScope()
	var out appwire.MessagePage
	anchor := query.Anchor
	if anchor.SessionID == "" {
		anchor.SessionID = scope.sessionID
	}
	if !validPosition(anchor) {
		return out, errs.New(errs.CodeInvalidArgument, "invalid message position")
	}
	db, err := scope.open(ctx, anchor.SessionID)
	if err != nil {
		return out, err
	}
	defer scope.close(db)
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	client := tx.Client()
	rows, err := client.QueryContext(ctx, messageLinks+`
 SELECT l.position,m.role,
 CASE WHEN m.role='assistant' AND m.kind='text' AND EXISTS (
    SELECT 1 FROM sessions s,json_each(s.metadata,'$.ConvertedPlans') plan
    WHERE s.id=l.session_id AND plan.value=l.position
 ) AND NOT EXISTS (
    SELECT 1 FROM transcript_messages later WHERE later.turn_id=m.turn_id AND later.role='assistant' AND later.id>m.id
 ) THEN 'proposed_plan' ELSE m.kind END,
 m.body,m.coverage,m.question_item_ids,m.attachments
 FROM links l JOIN transcript_messages m ON m.turn_id=l.turn_id
 WHERE l.turn_id=?5 AND m.id=?6 AND m.role<>''`, scope.args(anchor.SessionID, anchor.TurnID, anchor.Sequence)...)
	if err != nil {
		return out, err
	}
	m := &out.Message
	var position int64
	var text string
	var questions, attachments []byte
	if !rows.Next() {
		return out, errors.Join(rows.Err(), rows.Close(), errs.ErrNotFound)
	}
	err = rows.Scan(&position, &m.Role, &m.Kind, &text, &m.Coverage, &questions, &attachments)
	if err = errors.Join(err, rows.Close()); err != nil {
		return out, err
	}
	if len(questions) > 0 {
		if err := json.Unmarshal(questions, &m.QuestionItemIDs); err != nil {
			return out, err
		}
	}
	if len(attachments) > 0 {
		if err := json.Unmarshal(attachments, &m.Attachments); err != nil {
			return out, err
		}
		for i, file := range m.Attachments {
			_, err := getMedia(scope.home, file.Hash)
			m.Attachments[i].Unavailable = err != nil
		}
	}
	chars := []rune(text)
	if anchor.Offset > len(chars) {
		return out, errs.New(errs.CodeInvalidArgument, "invalid character offset")
	}
	end := min(len(chars), anchor.Offset+messagePageChars)
	m.Position, m.TotalChars, m.Text = anchor, len(chars), string(chars[anchor.Offset:end])
	if end < len(chars) {
		out.Continue = new(anchor)
		out.Continue.Offset = end
	}
	if anchor.Offset > 0 {
		out.Earlier = new(anchor)
		out.Earlier.Offset = max(0, anchor.Offset-messagePageChars)
	}
	out.Previous, err = scope.neighbor(ctx, client, anchor, position, false)
	if err != nil {
		return out, err
	}
	out.Next, err = scope.neighbor(ctx, client, anchor, position, true)
	return out, err
}

func (s messageScope) neighbor(ctx context.Context, db *ent.Client, p appwire.MessagePosition, position int64, forward bool) (*appwire.MessagePosition, error) {
	comparison, order := "<", "DESC"
	if forward {
		comparison, order = ">", "ASC"
	}
	rows, err := db.QueryContext(ctx, messageLinks+`
 SELECT l.turn_id,m.id FROM links l JOIN transcript_messages m ON m.turn_id=l.turn_id
 WHERE m.role<>'' AND (l.position,m.id) `+comparison+` (?5,?6)
 ORDER BY l.position `+order+`,m.id `+order+` LIMIT 1`, s.args(p.SessionID, position, p.Sequence)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	result := &appwire.MessagePosition{SessionID: p.SessionID}
	return result, rows.Scan(&result.TurnID, &result.Sequence)
}

func (s *Store) LatestUserMessage(ctx context.Context) (appwire.MessagePosition, error) {
	scope := s.messageScope()
	var p appwire.MessagePosition
	db, err := scope.open(ctx, scope.sessionID)
	if err != nil {
		return p, err
	}
	defer scope.close(db)
	rows, err := db.QueryContext(ctx, messageLinks+`
 SELECT l.session_id,l.turn_id,m.id FROM links l JOIN transcript_messages m ON m.turn_id=l.turn_id
 WHERE m.role='user' ORDER BY l.position DESC,m.id DESC LIMIT 1`, scope.args(scope.sessionID)...)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	if !rows.Next() {
		return p, errors.Join(rows.Err(), errs.ErrNotFound)
	}
	err = rows.Scan(&p.SessionID, &p.TurnID, &p.Sequence)
	return p, err
}
