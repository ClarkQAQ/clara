package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Passkey struct {
	ent.Schema
}

func (Passkey) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("passkeys")}
}

func (Passkey) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id"),
		field.String("rp_id"),
		field.String("name"),
		field.Bytes("credential").Sensitive(),
		field.Int64("created_at"),
		field.Int64("last_used_at").Default(0),
	}
}

func (Passkey) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("passkeys").Field("account_id").Unique().Required(),
	}
}

func (Passkey) Indexes() []ent.Index {
	return []ent.Index{index.Fields("account_id", "rp_id")}
}

type EmailChange struct {
	ent.Schema
}

func (EmailChange) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("email_changes")}
}

func (EmailChange) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id"),
		field.String("session_id"),
		field.String("old_email"),
		field.String("new_email"),
		field.Bytes("code_digest").Sensitive(),
		field.Int64("expires_at"),
		field.Int64("retry_at"),
		field.Int("attempts").Default(0),
	}
}

func (EmailChange) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("email_changes").Field("account_id").Unique().Required(),
	}
}

func (EmailChange) Indexes() []ent.Index {
	return []ent.Index{index.Fields("account_id").Unique(), index.Fields("expires_at")}
}

type EmailChangeNotice struct {
	ent.Schema
}

func (EmailChangeNotice) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("email_change_notices")}
}

func (EmailChangeNotice) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id"),
		field.String("old_email"),
		field.Int64("expires_at"),
		field.Int64("next_attempt_at"),
	}
}

func (EmailChangeNotice) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("email_change_notices").Field("account_id").Unique().Required(),
	}
}

func (EmailChangeNotice) Indexes() []ent.Index {
	return []ent.Index{index.Fields("next_attempt_at")}
}
