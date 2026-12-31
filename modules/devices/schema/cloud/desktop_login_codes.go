package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type DesktopLoginCode struct {
	ent.Schema
}

func (DesktopLoginCode) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("desktop_login_codes")}
}

func (DesktopLoginCode) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").StorageKey("digest").NotEmpty(),
		field.String("source_session"),
		field.String("redirect_uri"),
		field.String("code_challenge"),
		field.Int64("expires_at"),
	}
}

func (DesktopLoginCode) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("session", account.Session.Type).Ref("desktop_login_codes").Field("source_session").Unique().Required(),
	}
}

func (DesktopLoginCode) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("expires_at").StorageKey("desktop_login_codes_expiry"),
	}
}
