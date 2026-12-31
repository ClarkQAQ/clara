package schema

import (
	"encoding/json"

	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type BillingOrder struct{ ent.Schema }

func (BillingOrder) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("number").Unique(),
		field.String("account_id"),
		field.String("idempotency_key"),
		field.String("kind"),
		field.String("code").Default(""),
		field.String("state"),
		field.String("refund_state").Default(""),
		field.Bool("payment_open").Default(false),
		field.Int64("subscription_id").Default(0),
		field.Int64("created_at"),
		field.Int64("expires_at"),
		field.JSON("snapshot", json.RawMessage{}),
	}
}

func (BillingOrder) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("billing_orders").Field("account_id").Unique().Required(),
	}
}

func (BillingOrder) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "idempotency_key").Unique(),
		index.Fields("account_id", "id"),
		index.Fields("subscription_id", "state"),
		index.Fields("code", "state", "account_id"),
		index.Fields("refund_state", "id"),
		index.Fields("payment_open", "id"),
		index.Fields("state", "expires_at"),
	}
}

type RedemptionCode struct{ ent.Schema }

func (RedemptionCode) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("code").Unique(),
		field.String("tier_id").Default(""),
		field.Int64("duration_ms").Default(0),
		field.Bool("monthly").Default(false),
		field.String("amount").Default(""),
		field.Int64("max_uses"),
		field.Int64("per_account"),
		field.Int64("used").Default(0),
		field.Int64("expires_at"),
		field.Int64("created_at"),
		field.Bool("disabled").Default(false),
	}
}

type BillingPreference struct{ ent.Schema }

func (BillingPreference) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id").Unique(),
		field.Int64("subscription_id").Default(0),
		field.String("offer_id").Default(""),
		field.String("renewal_price").Default(""),
		field.Int64("renewal_duration_ms").Default(0),
		field.Bool("renewal_monthly").Default(false),
		field.String("renewal_status").Default(""),
		field.Int64("renew_at").Default(0),
		field.String("threshold").Default(""),
		field.String("target").Default(""),
		field.String("topup_status").Default(""),
		field.String("debug_result").Default("succeeded"),
		field.String("debug_refund").Default("succeeded"),
		field.Bool("check_balance").Default(false),
	}
}

func (BillingPreference) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("billing_preferences").Field("account_id").Unique().Required(),
	}
}

func (BillingPreference) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("renew_at"), index.Fields("check_balance"),
	}
}

type PaymentApplication struct{ ent.Schema }

func (PaymentApplication) Fields() []ent.Field {
	return []ent.Field{
		field.String("id"),
		field.String("provider").Immutable(),
		field.String("name"),
		field.String("app_id").Immutable(),
		field.String("seller_id").Immutable(),
		field.Bool("sandbox").Immutable(),
		field.Bool("enabled"),
		field.Bool("current"),
		field.Int64("revision"),
		field.Bytes("private_key").Sensitive(),
		field.Bytes("public_key").Sensitive(),
	}
}
