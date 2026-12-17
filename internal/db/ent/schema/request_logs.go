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

type RequestLog struct {
	ent.Schema
}

func (RequestLog) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("request_logs")}
}

func (RequestLog) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("sequence"),
		field.String("account_id"),
		field.String("kind").Default("model"),
		field.String("alias"),
		field.String("protocol"),
		field.String("state"),
		field.Int64("status").Default(0),
		field.Int64("created_at"),
		field.Int64("finished_at").Default(0),
		field.JSON("attempts", json.RawMessage{}).Default(json.RawMessage("[]")),
		field.JSON("usage", json.RawMessage{}).Optional(),
		field.Int64("tokens").Optional().Nillable(),
		field.Int64("price_version").Default(0),
		field.JSON("price", json.RawMessage{}).Optional(),
		field.String("price_name").Default(""),
		field.String("billing_currency").Default(""),
		field.String("amount").Optional().Nillable(),
		field.String("balance_amount").Optional().Nillable(),
		field.String("account_name").Default(""),
		field.String("inbound_protocol").Default(""),
		field.JSON("upstream", json.RawMessage{}).Optional(),
		field.Float("tps").Optional().Nillable(),
		field.Int64("retry_started_at").Default(0),
		field.Int64("prior_failed_ms").Default(0),
	}
}

func (RequestLog) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("request_bodies", RequestBody.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (RequestLog) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("id").StorageKey("requests_running").Annotations(entsql.IndexWhere("finished_at=0")),
		index.Fields("created_at", "id").StorageKey("requests_finished_time").Annotations(entsql.IndexWhere("finished_at>0")),
		index.Fields("account_id", "id").StorageKey("requests_account_sequence"),
	}
}
