package schema

import (
	"encoding/json"

	account "clara/internal/selected/account/schema/cloud"
	"clara/pkg/util/id"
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
		field.String("public_id").Optional().Unique().DefaultFunc(func() string { return id.New("libfile") }),
		field.String("account_id"),
		field.String("creator_id").Default("").Immutable(),
		field.String("namespace").Default(""),
		field.String("media_class").Default(""),
		field.String("library_source").Default(""),
		field.String("library_name").Default(""),
		field.Bytes("library_sort_key").Optional(),
		field.Int64("library_parent_id").Default(0),

		field.Bool("library_hidden").Default(false),
		field.Int64("created_at").Default(0),
		field.Bytes("path").NotEmpty().MaxLen(4096),
		field.String("search_path").Default(""),
		field.String("digest").Optional().Nillable(),
		field.Int64("mode"),
		field.Int64("modified_at"),
		field.JSON("meta", json.RawMessage{}).Optional(),
		field.Int64("meta_revision").Default(0),
		field.Text("okf_header").Default(""),
		field.Bytes("path_hash").MinLen(32).MaxLen(32),
		field.String("origin_conversation_id").Default(""),
		field.String("origin_conversation_title").Default(""),
	}
}

func (File) Hooks() []ent.Hook {
	return []ent.Hook{filePathHook(true)}
}

func (File) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("blob", Blob.Type).Ref("files").Field("digest").Unique(),
		edge.From("account", account.Account.Type).Ref("files").Field("account_id").Unique().Required(),
	}
}

func (File) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "namespace", "path_hash").Unique(),
		index.Fields("account_id", "namespace", "id"),
		index.Fields("account_id", "library_parent_id", "library_name"),
		index.Fields("account_id", "library_parent_id", "modified_at", "id"),
		index.Fields("account_id", "media_class", "id"),
		index.Fields("account_id", "media_class", "library_source", "modified_at", "id"),
		index.Fields("digest").StorageKey("files_digest"),
		index.Fields("account_id", "namespace", "modified_at", "id"),
		index.Fields("account_id", "namespace", "origin_conversation_id"),
	}
}
