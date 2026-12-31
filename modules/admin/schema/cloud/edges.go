package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
)

func ExtendAccount() []ent.Edge {
	return []ent.Edge{
		edge.To("feedback_entries", MessageFeedback.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
