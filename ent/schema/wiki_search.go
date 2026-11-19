package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type WikiSearchTerm struct{ ent.Schema }

func (WikiSearchTerm) Fields() []ent.Field {
	return []ent.Field{
		field.String("page_id").Immutable(),
		field.String("space_id").Immutable(),
		field.String("term").NotEmpty().MaxLen(128).Immutable(),
		field.Int("weight").Positive(),
	}
}

func (WikiSearchTerm) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("page", WikiPage.Type).Field("page_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WikiSearchTerm) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("page_id", "term").Unique(),
		index.Fields("term", "space_id", "page_id"),
	}
}

type WikiSearchDocument struct{ ent.Schema }

func (WikiSearchDocument) Fields() []ent.Field {
	return []ent.Field{
		field.String("page_id").NotEmpty().Unique().Immutable(),
		field.String("title_key"),
		field.Text("body"),
	}
}

func (WikiSearchDocument) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("page", WikiPage.Type).Field("page_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WikiSearchDocument) Indexes() []ent.Index {
	return []ent.Index{index.Fields("page_id").Unique()}
}
