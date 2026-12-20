package schema

import (
	"encoding/json"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

type ToolChannel struct{ ent.Schema }

func (ToolChannel) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("kind").Immutable(),
		field.Int64("revision").Default(1),
		field.JSON("config", json.RawMessage{}),
		field.Bytes("credentials").Optional().Sensitive(),
	}
}
