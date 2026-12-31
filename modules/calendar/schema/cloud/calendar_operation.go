package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type CalendarOperation struct{ ent.Schema }

func (CalendarOperation) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("calendar_operations")}
}

func (CalendarOperation) Fields() []ent.Field {
	return []ent.Field{
		field.String("account_id").Immutable(),
		field.String("operation_id").MaxLen(256).NotEmpty().Immutable(),
		field.Bytes("request_hash").MinLen(32).MaxLen(32).Immutable(),
		field.String("entry_id").Immutable(),
		field.Int64("entry_version").Immutable(),
	}
}

func (CalendarOperation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("calendar_operations").Field("account_id").Unique().Required().Immutable(),
	}
}

func (CalendarOperation) Indexes() []ent.Index {
	return []ent.Index{index.Fields("account_id", "operation_id").Unique()}
}
