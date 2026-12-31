package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type Automation struct {
	ent.Schema
}

func (Automation) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("automations")}
}

func (Automation) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id"),
		field.String("title"),
		field.String("expression"),
		field.String("prompt"),
		field.Int64("next_at"),
		field.Bool("enabled"),
		field.Enum("kind").Values("cron", "inbox", "imap").Default("cron"),
		field.Bytes("inbox_token_hash").Default([]byte{}),
		field.Int64("trigger_revision").Default(1),
		field.String("imap_host").Default(""),
		field.Int64("imap_port").Default(0),
		field.String("imap_username").Default(""),
		field.String("imap_mailbox").Default(""),
		field.Bytes("imap_password").Default([]byte{}).Sensitive(),
		field.Int64("imap_uid_validity").Default(0),
		field.Int64("imap_last_uid").Default(0),
		field.Int64("imap_next_check_at").Default(0),
		field.Int64("imap_last_checked_at").Default(0),
		field.String("imap_error").Default(""),
		field.Bytes("inbox_token_ciphertext").Default([]byte{}).Sensitive(),
	}
}

func (Automation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("automations").Field("account_id").Unique().Required(),
		edge.To("automation_messages", AutomationMessage.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("automation_runs", AutomationRun.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
