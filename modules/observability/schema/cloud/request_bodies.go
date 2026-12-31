package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type RequestBody struct {
	ent.Schema
}

func (RequestBody) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("request_bodies")}
}

func (RequestBody) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("sequence"),
		field.Enum("direction").Values("input", "output"),
		field.String("state"),
		field.String("format").Default(""),
		field.Bytes("body").Optional(),
	}
}

func (RequestBody) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("request", RequestLog.Type).Ref("request_bodies").Field("sequence").Unique().Required(),
	}
}

func (RequestBody) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("sequence", "direction").Unique(),
	}
}
