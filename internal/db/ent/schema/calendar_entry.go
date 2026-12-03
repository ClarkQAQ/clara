package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type CalendarEntry struct{ ent.Schema }

func (CalendarEntry) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("calendar_entries")}
}

func (CalendarEntry) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty().Immutable(),
		field.String("account_id").Immutable(),
		field.Enum("kind").Values("event", "task").Immutable(),
		field.String("title"),
		field.Text("notes").Default(""),
		field.Text("location").Default(""),
		field.Text("search_text").Default(""),
		field.String("start_date").MaxLen(10).Default(""),
		field.String("end_date").MaxLen(10).Default(""),
		field.String("due_date").MaxLen(10).Default(""),
		field.Int64("start_at").Optional().Nillable(),
		field.Int64("end_at").Optional().Nillable(),
		field.Int64("due_at").Optional().Nillable(),
		field.Int64("completed_at").Optional().Nillable(),
		field.Int64("created_at").Immutable(),
		field.Int64("updated_at"),
		field.Int64("version").Default(1),
	}
}

func (CalendarEntry) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("calendar_entries").Field("account_id").Unique().Required().Immutable(),
	}
}

func (CalendarEntry) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "created_at", "id"),
		index.Fields("account_id", "start_date"),
		index.Fields("account_id", "start_at"),
		index.Fields("account_id", "due_date"),
		index.Fields("account_id", "due_at"),
	}
}
