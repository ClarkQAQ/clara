package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"unicode/utf8"

	entsession "clara/internal/session/internal/ent/session"
	"clara/internal/session/internal/ent/sessionturn"
	entturn "clara/internal/session/internal/ent/turn"
	"clara/pkg/appwire"
	"clara/pkg/util/errs"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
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

	builder := entsql.Dialect(dialect.SQLite)
	sessions := builder.Table(entsession.Table).As("s")
	links := builder.Table(sessionturn.Table).As("st")
	turns := builder.Table(entturn.Table).As("t")
	sessionColumn, turnColumn, transcript := sessions.C(entsession.FieldID), turns.C(entturn.FieldID), turns.C(entturn.FieldTranscript)
	selector := builder.Select(sessionColumn, turnColumn, transcript).From(sessions).
		Join(links).On(sessionColumn, links.C(sessionturn.FieldSessionID)).
		Join(turns).On(links.C(sessionturn.FieldTurnID), turnColumn).
		Where(entsql.EQ(sessions.C(entsession.FieldProject), project)).
		Where(transcriptMatches(transcript, query.Query)).
		OrderBy(entsql.Desc(turnColumn), sessionColumn).Limit(searchPageSize + 1)
	if sessionID != "" {
		selector.Where(entsql.EQ(sessionColumn, sessionID))
	}
	if cursor.TurnID != "" {
		selector.Where(entsql.Or(
			entsql.LT(turnColumn, cursor.TurnID),
			entsql.And(entsql.EQ(turnColumn, cursor.TurnID), entsql.GT(sessionColumn, cursor.SessionID)),
		))
	}
	statement, args := selector.Query()
	rows, err := db.QueryContext(ctx, statement, args...)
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

func transcriptMatches(transcript, query string) *entsql.Predicate {
	prompt := entsql.P(func(b *entsql.Builder) {
		b.WriteString("NOT coalesce(json_extract(").Ident(transcript).WriteString(", '$.Internal'), false)").
			WriteString(" AND instr(json_extract(").Ident(transcript).WriteString(", '$.Prompt'), ").Arg(query).WriteString(") > 0")
	})
	cells := entsql.P(func(b *entsql.Builder) {
		b.WriteString("EXISTS (SELECT 1 FROM json_each(").Ident(transcript).WriteString(", '$.Cells') AS cell ").
			WriteString("WHERE json_extract(cell.value, '$.Kind') IN ('user', 'assistant') ").
			WriteString("AND instr(json_extract(cell.value, '$.Text'), ").Arg(query).WriteString(") > 0)")
	})
	return entsql.Or(prompt, cells)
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
