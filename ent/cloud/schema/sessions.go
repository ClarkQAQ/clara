package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Session struct {
	ent.Schema
}

func (Session) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("sessions")}
}

func (Session) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").StorageKey("digest").NotEmpty(),
		field.String("account_id"),
		field.String("origin_id").Default(""),
		field.String("nostr_pubkey").Default(""),
		field.Int64("security_verified_at").Default(0),
		field.String("authenticator_id").Default(""),
		field.Bool("desktop").Default(false),
		field.String("client_id").Default(""),
		field.String("browser").Default(""),
		field.String("platform").Default(""),
		field.String("device_name").Default(""),
		field.Int64("signed_in_at").Default(0),
	}
}

func (Session) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("sessions").Field("account_id").Unique().Required(),
		edge.To("login_grants", LoginGrant.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("desktop_login_codes", DesktopLoginCode.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("desktop_device_grants", DesktopDeviceGrant.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("nostr_challenges", NostrChallenge.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Session) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id").StorageKey("sessions_account"),
		index.Fields("account_id", "desktop", "client_id").Unique().StorageKey("sessions_account_client").
			Annotations(entsql.IndexWhere("client_id <> '' AND origin_id = ''")),
	}
}
