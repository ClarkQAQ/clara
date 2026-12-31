package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
)

func ExtendAccount() []ent.Edge {
	return []ent.Edge{
		edge.To("automation_runs", AutomationRun.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("automations", Automation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
