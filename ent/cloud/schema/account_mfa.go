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

type AccountMFA struct {
	ent.Schema
}

func (AccountMFA) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("account_mfa")}
}

func (AccountMFA) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id").Unique().Immutable(),
		field.Bytes("ciphertext").Sensitive(),
		field.Strings("recovery_digests").Sensitive(),
		field.Int64("last_step"),
		field.Int("failed_attempts").Default(0),
		field.Int64("retry_at").Default(0),
	}
}

func (AccountMFA) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("mfa").Field("account_id").Unique().Required().Immutable(),
	}
}

type MFAChallenge struct {
	ent.Schema
}

func (MFAChallenge) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("mfa_challenges")}
}

func (MFAChallenge) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id").Immutable(),
		field.Enum("purpose").Values("setup", "login"),
		field.String("session_id").Default(""),
		field.String("authenticator_id").Default(""),
		field.Bytes("ciphertext").Optional().Sensitive(),
		field.JSON("login_data", json.RawMessage{}).Optional().Sensitive(),
		field.Int64("expires_at"),
		field.Int("failed_attempts").Default(0),
	}
}

func (MFAChallenge) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("mfa_challenges").Field("account_id").Unique().Required().Immutable(),
	}
}

func (MFAChallenge) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "purpose"),
		index.Fields("expires_at"),
	}
}
