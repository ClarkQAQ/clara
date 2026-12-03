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

type SidebarGroup struct {
	ent.Schema
}

func (SidebarGroup) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("sidebar_groups")}
}

func (SidebarGroup) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id"),
		field.String("title"),
		field.Bool("collapsed").Default(false),
		field.Int64("position"),
		field.String("icon").Default("folder"),
		field.String("color").Default(""),
		field.Bool("pinned").Default(false),
		// Retained for migrating old projects that used an isolated workspace.
		field.Bool("workspace_access").Default(true),
		field.Int64("workspace_folder_id").Default(0),
		field.JSON("knowledge_references", json.RawMessage{}).Optional().Default(json.RawMessage("[]")),
	}
}

func (SidebarGroup) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("sidebar_groups").Field("account_id").Unique().Required(),
	}
}

func (SidebarGroup) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "position").StorageKey("sidebar_groups_account"),
		index.Fields("account_id", "workspace_folder_id").StorageKey("sidebar_groups_workspace_folder"),
	}
}
