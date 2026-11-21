package schema

import (
	"encoding/json"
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
		field.String("kind").Default(""),
		field.Bytes("path").NotEmpty().MaxLen(4096),
		field.String("search_path").Default(""),
		field.String("digest").Optional().Nillable(),
		field.Int64("mode"),
		field.Int64("modified_at"),
		field.JSON("meta", json.RawMessage{}).Optional(),
		field.Int64("meta_revision").Default(0),
		field.Text("search_text").Default(""),
		field.Bool("search_indexed").Default(false),
		field.Bytes("path_hash").MinLen(32).MaxLen(32),
		field.String("origin_conversation_id").Default(""),
		field.String("origin_conversation_title").Default(""),
		field.String("attachment_submission_key").Default(""),
	}
}

func (File) Hooks() []ent.Hook {
	return []ent.Hook{filePathHook(true)}
}

func (File) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("blob", Blob.Type).Ref("files").Field("digest").Unique(),
		edge.From("account", Account.Type).Ref("files").Field("account_id").Unique().Required(),
	}
}

func (File) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "kind", "path_hash").Unique(),
		index.Fields("digest").StorageKey("files_digest"),
		index.Fields("search_indexed", "id"),
		index.Fields("account_id", "kind", "modified_at", "id"),
		index.Fields("account_id", "kind", "origin_conversation_id"),
	}
}
