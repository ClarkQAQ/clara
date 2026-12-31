package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type BlobTransfer struct {
	ent.Schema
}

func (BlobTransfer) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty().Immutable(),
		field.String("account_id").Default("").Immutable(),
		field.String("kind").NotEmpty().Immutable(),
		field.String("bucket").NotEmpty().Immutable(),
		field.String("object_key").NotEmpty().Immutable(),
		field.Text("target").Default("").Immutable(),
		field.Int64("size").Default(0).Immutable(),
		field.Int64("expires_at").Immutable(),
		field.Int64("cleanup_at"),
		field.Int64("progress_bytes").Default(0),
		field.Bool("completed").Default(false),
		field.String("revision").Default(""),
	}
}

func (BlobTransfer) Indexes() []ent.Index {
	return []ent.Index{index.Fields("cleanup_at"), index.Fields("account_id", "expires_at")}
}
