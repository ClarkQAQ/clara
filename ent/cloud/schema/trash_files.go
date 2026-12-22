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

type TrashFile struct {
	ent.Schema
}

func (TrashFile) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("trash_files")}
}

func (TrashFile) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("public_id").Default(""),
		field.String("item_id"),
		field.String("creator_id").Default("").Immutable(),
		field.String("media_class").Default(""),
		field.Int64("library_parent_id").Default(0),
		field.Int64("created_at").Default(0),
		field.String("library_source").Default(""),
		field.Bytes("path").NotEmpty().MaxLen(4096),
		field.String("digest").Optional().Nillable(),
		field.Int64("mode"),
		field.Int64("modified_at"),
		field.Int64("node_id").Default(0),
		field.JSON("meta", json.RawMessage{}).Optional(),
		field.Int64("meta_revision").Default(0),
		field.Text("okf_header").Default(""),
		field.Bytes("path_hash").MinLen(32).MaxLen(32),
		field.String("origin_conversation_id").Default(""),
		field.String("origin_conversation_title").Default(""),
	}
}

func (TrashFile) Hooks() []ent.Hook {
	return []ent.Hook{filePathHook(false)}
}

func (TrashFile) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("item", TrashItem.Type).Ref("trash_files").Field("item_id").Unique().Required(),
		edge.From("blob", Blob.Type).Ref("trash_files").Field("digest").Unique(),
	}
}

func (TrashFile) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("item_id", "path_hash").Unique(),
		index.Fields("digest").StorageKey("trash_files_digest"),
	}
}
