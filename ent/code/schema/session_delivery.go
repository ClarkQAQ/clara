package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// SessionDelivery stores a single cross-process request and its receipt.
// Only the target session's writer can claim or complete a delivery.
type SessionDelivery struct{ ent.Schema }

func (SessionDelivery) Fields() []ent.Field {
	return []ent.Field{
		field.String("request_id").Unique(),
		field.String("target"),
		field.String("source"),
		field.String("operation"),
		field.Bytes("input"),
		field.Enum("state").Values("pending", "claimed", "done").Default("pending"),
		field.Bytes("output").Optional(),
		field.String("error").Optional(),
	}
}

func (SessionDelivery) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("target", "state"),
	}
}
