package schema

import (
	"encoding/json"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

// ContainerState serializes capacity changes across nodes that share pools.
// File contents, logs and live metrics are stored outside this control record.
type ContainerState struct{ ent.Schema }

func (ContainerState) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("container_state"), entsql.Checks(map[string]string{"container_state_singleton": "id = 1"})}
}

func (ContainerState) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("revision").Default(0),
		field.JSON("data", json.RawMessage{}),
	}
}
