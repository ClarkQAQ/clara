// Package records defines the optional hooks shared by chat and record providers.
package records

import (
	"context"
	"encoding/json"
	"slices"

	ent "clara/ent/cloud"
	"clara/ent/cloud/predicate"
	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"
)

// Hooks supplement a chat.contexts resolver with the same primary field.
type Hooks struct {
	// Decode reads a legacy conversation's meta.context. Return nil, nil for unrelated kinds.
	Decode func(kind string, raw json.RawMessage) (map[string]string, error)
	// Encode preserves the provider's original JSON field order for submission receipts.
	Encode func(fields map[string]string) (json.RawMessage, error)
	// Link persists a new, authorized, non-temporary submission in the caller's transaction.
	Link func(context.Context, *ent.Tx, *ent.Conversation, *ent.Submission, map[string]string) error
	// Match adds legacy metadata or durable links to the account-scoped query.
	Match func(account string, fields map[string]string) predicate.Conversation
}

// Match groups a complete JSON identity as one alternative in an OR predicate.
func Match(column string, fields map[string]string, path ...string) func(*sql.Selector) {
	path = slices.Clip(path)
	return func(s *sql.Selector) {
		if len(fields) == 0 {
			s.Where(sql.False())
			return
		}
		criteria := make([]*sql.Predicate, 0, len(fields))
		for field, value := range fields {
			criteria = append(criteria, sqljson.ValueEQ(s.C(column), value, sqljson.Path(append(path, field)...)))
		}
		s.Where(sql.And(criteria...))
	}
}
