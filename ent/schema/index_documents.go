package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type IndexDocument struct {
	ent.Schema
}

func (IndexDocument) Hooks() []ent.Hook {
	return []ent.Hook{searchTextHook}
}

func (IndexDocument) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("index_documents")}
}

func (IndexDocument) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("digest").Unique(),
		field.String("name"),
		field.String("description"),
		field.String("tags"),
		field.String("body"),
		field.String("search_name"),
		field.String("search_description"),
		field.String("search_tags"),
		field.String("search_body"),
	}
}

func (IndexDocument) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("blob", Blob.Type).Ref("index_documents").Field("digest").Unique().Required(),
	}
}
