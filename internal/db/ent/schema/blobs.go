package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Blob struct {
	ent.Schema
}

func (Blob) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("blobs")}
}

func (Blob) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").StorageKey("digest").NotEmpty(),
		field.Int64("checksum"),
		field.Int64("size"),
		field.Int64("created_at").Default(0).Immutable(),
		field.Int64("touched_at"),
	}
}

func (Blob) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("created_at", "id"),
		index.Fields("touched_at", "id"),
		index.Fields("size", "id"),
	}
}

func (Blob) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("files", File.Type),
		edge.To("index_documents", IndexDocument.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("special_files", SpecialFile.Type),
		edge.To("trash_files", TrashFile.Type),
	}
}
