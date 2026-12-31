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

type AutomationRun struct {
	ent.Schema
}

func (AutomationRun) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("automation_runs")}
}

func (AutomationRun) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("automation_id"),
		field.String("account_id"),
		field.String("prompt"),
		field.Int64("scheduled_at"),
		field.Bool("delivered").Default(false),
		field.Int64("next_attempt_at").Default(0),
	}
}

func (AutomationRun) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("automation_runs").Field("account_id").Unique().Required(),
		edge.From("automation", Automation.Type).Ref("automation_runs").Field("automation_id").Unique().Required(),
		edge.To("automation_messages", AutomationMessage.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (AutomationRun) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("automation_id", "scheduled_at", "id").StorageKey("automation_run_history"),
		index.Fields("next_attempt_at", "scheduled_at", "id").StorageKey("automation_pending_runs").Annotations(entsql.IndexWhere("delivered=FALSE")),
	}
}
