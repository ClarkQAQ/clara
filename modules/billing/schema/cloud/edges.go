package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
)

func ExtendAccount() []ent.Edge {
	return []ent.Edge{
		edge.To("billing_adjustments", BillingAdjustment.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("billing_orders", BillingOrder.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("billing_preferences", BillingPreference.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("billing_charges", BillingCharge.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("billing_reservations", BillingReservation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("billing_subscriptions", BillingSubscription.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("usage_months", UsageMonth.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
