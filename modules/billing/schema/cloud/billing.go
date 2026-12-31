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

type BillingCatalog struct{ ent.Schema }

func (BillingCatalog) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("billing_catalog"), entsql.Checks(map[string]string{"billing_catalog_singleton": "id = 1"})}
}

func (BillingCatalog) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("revision").Default(0),
		field.JSON("settings", json.RawMessage{}),
	}
}

type BillingSubscription struct{ ent.Schema }

func (BillingSubscription) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("billing_subscriptions")}
}

func (BillingSubscription) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id"),
		field.String("tier_id"),
		field.String("tier_name"),
		field.Bool("is_default").Default(false),
		field.Int64("default_duration_ms"),
		field.Int64("monthly_anchor").Default(0),
		field.String("monthly_timezone").Default(""),
		field.Bool("unlimited"),
		field.Int64("starts_at"),
		field.Int64("ends_at"),
	}
}

func (BillingSubscription) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("billing_subscriptions").Field("account_id").Unique().Required(),
		edge.To("windows", BillingWindow.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (BillingSubscription) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "id"),
		index.Fields("tier_id", "ends_at"),
		index.Fields("account_id", "tier_id").Unique().Annotations(entsql.IndexWhere("is_default")),
	}
}

type BillingWindow struct{ ent.Schema }

func (BillingWindow) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("billing_windows")}
}

func (BillingWindow) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("subscription_id"),
		field.String("rule_id"),
		field.String("name"),
		field.Int("position"),
		field.Int64("starts_at"),
		field.Int64("period_ms"),
		field.Int64("next_period_ms"),
		field.String("amount"),
		field.String("used").Default("0"),
		field.Bool("current").Default(true),
	}
}

func (BillingWindow) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("subscription", BillingSubscription.Type).Ref("windows").Field("subscription_id").Unique().Required(),
	}
}

func (BillingWindow) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("subscription_id", "rule_id").Unique().Annotations(entsql.IndexWhere("current")),
	}
}

type BillingReservation struct{ ent.Schema }

func (BillingReservation) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("billing_reservations")}
}

func (BillingReservation) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("request_sequence"),
		field.String("account_id"),
		field.Enum("source").Values("subscription", "balance"),
		field.JSON("window_ids", []int64{}),
	}
}

func (BillingReservation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("billing_reservations").Field("account_id").Unique().Required(),
	}
}

type BillingAdjustment struct{ ent.Schema }

func (BillingAdjustment) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("billing_adjustments")}
}

func (BillingAdjustment) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id"),
		field.String("idempotency_key"),
		field.String("input_hash"),
		field.String("currency"),
		field.String("balance_delta"),
		field.String("kind").Default("adjustment"),
		field.String("reference").Default(""),
		field.String("balance_after").Default(""),
		field.Int64("created_at"),
	}
}

func (BillingAdjustment) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("billing_adjustments").Field("account_id").Unique().Required(),
	}
}

func (BillingAdjustment) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "idempotency_key").Unique(),
		index.Fields("account_id", "created_at", "id"),
		index.Fields("created_at", "id"),
	}
}

type BillingCharge struct{ ent.Schema }

func (BillingCharge) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("billing_charges")}
}

func (BillingCharge) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("request_sequence"),
		field.String("account_id"),
		field.String("source"),
		field.String("currency"),
		field.String("amount"),
		field.String("quota_amount"),
		field.String("balance_amount"),
		field.String("kind").Default("model"),
		field.Int64("quantity").Default(0),
		field.String("model_alias").Default(""),
		field.String("balance_after").Default(""),
		field.Int64("created_at"),
	}
}

func (BillingCharge) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("billing_charges").Field("account_id").Unique().Required(),
	}
}

func (BillingCharge) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "created_at", "id"),
		index.Fields("created_at", "id"),
	}
}
