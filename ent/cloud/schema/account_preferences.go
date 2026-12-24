package schema

import (
	"encoding/json"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type AccountPreference struct {
	ent.Schema
}

func (AccountPreference) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("account_preferences")}
}

func (AccountPreference) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("account_id").Unique(),
		field.JSON("appearance", json.RawMessage{}).Optional(),
		field.JSON("sidebar", json.RawMessage{}).Optional(),
		field.Int64("appearance_version").Default(0),
		field.Int64("sidebar_version").Default(0),
		field.JSON("composer", json.RawMessage{}).Optional(),
		field.Int64("composer_version").Default(0),
		field.Bool("delete_conversation_files").Default(false),
		field.String("chat_folder_id").Default(""),
		field.Int64("chat_folder_version").Default(0),
		field.Int64("library_notifications_read").Default(0),
		field.String("locale").Default(""),
		field.Int64("locale_version").Default(0),
		field.String("calendar_timezone").Default(""),
		field.Bool("calendar_show_lunar").Default(false),
		field.Int64("calendar_version").Default(0),
	}
}

func (AccountPreference) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", Account.Type).Ref("account_preferences").Field("account_id").Unique().Required(),
	}
}
