package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type File struct {
	ent.Schema
}

func (File) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("files")}
}

func (File) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id"),
		field.Bytes("path").NotEmpty().MaxLen(4096),
		field.String("digest").Optional().Nillable(),
		field.Int64("mode"),
		field.Int64("modified_at"),
		field.Bytes("path_hash").MinLen(32).MaxLen(32),
	}
}

func (File) Hooks() []ent.Hook {
	return []ent.Hook{filePathHook(false)}
}

func (File) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("blob", Blob.Type).Ref("files").Field("digest").Unique(),
		edge.From("account", Account.Type).Ref("files").Field("account_id").Unique().Required(),
	}
}

func (File) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "path_hash").Unique(),
		index.Fields("digest").StorageKey("files_digest"),
	}
}
