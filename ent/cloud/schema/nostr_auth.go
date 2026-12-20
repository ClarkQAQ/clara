package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type NostrChallenge struct {
	ent.Schema
}

func (NostrChallenge) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("nostr_challenges")}
}

func (NostrChallenge) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("session_id"),
		field.String("origin"),
		field.String("action"),
		field.Int64("expires_at"),
	}
}

func (NostrChallenge) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("session", Session.Type).Ref("nostr_challenges").Field("session_id").Unique().Required(),
	}
}

func (NostrChallenge) Indexes() []ent.Index {
	return []ent.Index{index.Fields("expires_at"), index.Fields("session_id")}
}

type NostrAuthEvent struct {
	ent.Schema
}

func (NostrAuthEvent) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("nostr_auth_events")}
}

func (NostrAuthEvent) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.Int64("expires_at"),
	}
}

func (NostrAuthEvent) Indexes() []ent.Index {
	return []ent.Index{index.Fields("expires_at")}
}
