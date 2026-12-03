package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"unicode/utf8"

	"clara/pkg/appwire"
	"clara/pkg/util/errs"
)

const searchPageSize = 20

// Search reads visible transcript text from existing SQLite sessions.
func Search(ctx context.Context, home, project, sessionID string, query appwire.SearchQuery) (appwire.SearchPage, error) {
	out := appwire.SearchPage{Matches: make([]appwire.SearchMatch, 0)}
	query.Query = strings.TrimSpace(query.Query)
	if query.Query == "" || utf8.RuneCountInString(query.Query) > 1024 {
		return out, errs.New(errs.CodeInvalidArgument, "search text must contain 1 to 1024 characters")
	}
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
	var cursor appwire.SearchCursor
	if query.Cursor != nil {
		cursor = *query.Cursor
		if !ValidID(cursor.SessionID) || !validRunID(cursor.TurnID) {
			return out, errs.New(errs.CodeInvalidArgument, "invalid search cursor")
		}
	}

	db, err := openDatabase(ctx, home, false)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer db.Close()

	rows, err := db.QueryContext(ctx, `
		SELECT s.id, t.id, t.transcript
		FROM sessions s
		JOIN session_turns st ON st.session_id = s.id
		JOIN turns t ON t.id = st.turn_id
		WHERE s.project = ?1 AND (?2 = '' OR s.id = ?2)
		AND (?3 = '' OR t.id < ?3 OR (t.id = ?3 AND s.id > ?4))
		AND (
			(NOT coalesce(json_extract(t.transcript, '$.Internal'), false)
			AND instr(json_extract(t.transcript, '$.Prompt'), ?5) > 0)
			OR EXISTS (
				SELECT 1 FROM json_each(t.transcript, '$.Cells') AS cell
				WHERE json_extract(cell.value, '$.Kind') IN ('user', 'assistant')
				AND instr(json_extract(cell.value, '$.Text'), ?5) > 0
			)
		)
		ORDER BY t.id DESC, s.id ASC
		LIMIT ?6`, project, sessionID, cursor.TurnID, cursor.SessionID, query.Query, searchPageSize+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(out.Matches) == searchPageSize {
			last := out.Matches[searchPageSize-1]
			out.Next = &appwire.SearchCursor{SessionID: last.SessionID, TurnID: last.TurnID}
			break
		}
		var match appwire.SearchMatch
		var raw []byte
		if err := rows.Scan(&match.SessionID, &match.TurnID, &raw); err != nil {
			return out, err
		}
		var turn Turn
		if err := json.Unmarshal(raw, &turn); err != nil {
			return out, err
		}
		match.Role, match.Snippet = matchingText(turn, query.Query)
		out.Matches = append(out.Matches, match)
	}
	return out, rows.Err()
}

func matchingText(turn Turn, query string) (string, string) {
	if !turn.Internal {
		if snippet, ok := matchingSnippet(turn.Prompt, query); ok {
			return "user", snippet
		}
	}
	for _, cell := range turn.Cells {
		if cell.Kind == "user" || cell.Kind == "assistant" {
			if snippet, ok := matchingSnippet(cell.Text, query); ok {
				return cell.Kind, snippet
			}
		}
	}
	return "", ""
}

func matchingSnippet(text, query string) (string, bool) {
	before, after, ok := strings.Cut(text, query)
	if !ok {
		return "", false
	}
	head, tail, hit := []rune(before), []rune(after), []rune(query)
	value := strings.TrimSpace(string(head[max(0, len(head)-60):]) + string(hit[:min(120, len(hit))]) + string(tail[:min(60, len(tail))]))
	return strings.Join(strings.Fields(value), " "), true
}
