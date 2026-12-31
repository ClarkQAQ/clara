package schema

import (
	"encoding/json"

	"clara/internal/selected/channels/cloud/wire"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ChannelDelivery struct {
	ent.Schema
}

func (ChannelDelivery) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("channel_deliveries")}
}

func (ChannelDelivery) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("turn_id"),
		field.String("message_id").Default(""),
		field.String("binding_id"),
		field.Bytes("credential").Sensitive(),
		field.String("body"),
		field.String("reply_key"),
		field.JSON("metadata", &wire.DeliveryMetadata{}).Optional(),
		field.String("state").Default("pending"),
		field.JSON("files", json.RawMessage{}).Default(json.RawMessage("[]")),
		field.Int64("progress").Default(0),
		field.Int64("interruption").Default(0),
		field.Int64("sequence"),
	}
}

func (ChannelDelivery) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("binding_id", "sequence").Unique(),
		index.Fields("binding_id", "state").StorageKey("outbox_pending"),
	}
}
