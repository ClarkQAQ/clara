package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
)

func ExtendAccount() []ent.Edge {
	return []ent.Edge{
		edge.To("calendar_entries", CalendarEntry.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("calendar_operations", CalendarOperation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
