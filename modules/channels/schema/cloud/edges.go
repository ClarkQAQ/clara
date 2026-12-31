package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
)

func ExtendAccount() []ent.Edge {
	return []ent.Edge{
		edge.To("channel_bindings", ChannelBinding.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("channel_pairings", ChannelPairing.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func ExtendMessage() []ent.Edge {
	return []ent.Edge{
		edge.To("channel_inputs", ChannelInput.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
