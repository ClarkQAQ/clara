package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Account struct {
	ent.Schema
}

func (Account) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("accounts")}
}

func (Account) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("email").Optional(),
		field.String("nostr_pubkey").Optional(),
		field.String("password_hash").Sensitive(),
		field.Bool("admin").Default(false),
		field.Bool("disabled").Default(false),
		field.Bool("details_live").Default(false),
		field.String("speech_voice").Default(""),
		field.Int64("created_at"),
		field.String("display_name").Default(""),
		field.String("billing_balance").Default("0"),
	}
}

func (Account) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("account_preferences", AccountPreference.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("api_keys", APIKey.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("login_grants", LoginGrant.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("oidc_identities", OIDCIdentity.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("passkeys", Passkey.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("email_changes", EmailChange.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("email_change_notices", EmailChangeNotice.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("mfa", AccountMFA.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("mfa_challenges", MFAChallenge.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("sessions", Session.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("trusted_devices", TrustedDevice.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Account) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("email").Unique(),
		index.Fields("nostr_pubkey").Unique(),
	}
}
