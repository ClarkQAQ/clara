package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type SpecialFile struct {
	ent.Schema
}

func (SpecialFile) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("special_files")}
}

func (SpecialFile) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id"),
		field.String("kind"),
		field.Bytes("path").NotEmpty().MaxLen(4096),
		field.String("digest").Optional().Nillable(),
		field.Int64("mode"),
		field.Int64("modified_at"),
		field.Bytes("path_hash").MinLen(32).MaxLen(32),
		field.String("search_path"),
	}
}

func (SpecialFile) Hooks() []ent.Hook {
	return []ent.Hook{filePathHook(true)}
}

func (SpecialFile) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("blob", Blob.Type).Ref("special_files").Field("digest").Unique(),
		edge.From("account", Account.Type).Ref("special_files").Field("account_id").Unique().Required(),
	}
}

func (SpecialFile) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "kind", "path_hash").Unique(),
		index.Fields("digest").StorageKey("special_files_digest"),
	}
}
