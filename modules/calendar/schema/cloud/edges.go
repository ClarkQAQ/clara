package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

func ExtendAccount() []ent.Edge {
	return []ent.Edge{
		edge.To("calendar_entries", CalendarEntry.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("calendar_operations", CalendarOperation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func ExtendAccountPreferenceFields() []ent.Field {
	return []ent.Field{field.Bool("calendar_show_lunar").Default(false)}
}
