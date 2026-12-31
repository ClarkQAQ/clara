package schema

import (
	"encoding/json"

	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ConversationCreateRequest struct {
	ent.Schema
}

func (ConversationCreateRequest) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("conversation_create_requests")}
}

func (ConversationCreateRequest) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id"),
		field.String("request_id"),
		field.String("conversation_id"),
		field.String("project_id"),
		field.String("title"),
		field.Bool("plan_mode").Optional().Nillable(),
		field.Bool("temporary").Default(false),
		field.Bool("temporary_personalization").Optional().Nillable().Immutable(),
		field.JSON("meta", json.RawMessage{}).Optional().Default(json.RawMessage("{}")),
	}
}

func (ConversationCreateRequest) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("conversation_create_requests").Field("account_id").Unique().Required(),
	}
}

func (ConversationCreateRequest) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "request_id").Unique(),
		index.Fields("conversation_id").StorageKey("temporary_create_requests_by_conversation").Annotations(entsql.IndexWhere("temporary=TRUE")),
	}
}
