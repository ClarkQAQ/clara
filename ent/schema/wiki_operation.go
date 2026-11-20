package schema

import (
	"encoding/json"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type WikiOperation struct{ ent.Schema }

func (WikiOperation) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty().Immutable(),
		field.String("account_id").Immutable(),
		field.String("action").Immutable(),
		field.String("request_hash").Immutable(),
		field.JSON("result", json.RawMessage{}).Immutable(),
		field.Int64("created_at").Immutable(),
	}
}

func (WikiOperation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("account", Account.Type).Field("account_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WikiOperation) Indexes() []ent.Index {
	return []ent.Index{index.Fields("account_id", "id")}
}
