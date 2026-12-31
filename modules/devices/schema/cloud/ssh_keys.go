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

type SSHKey struct {
	ent.Schema
}

func (SSHKey) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("ssh_keys")}
}

func (SSHKey) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("account_id"),
		field.String("name").NotEmpty(),
		field.String("public_key").NotEmpty(),
		field.String("fingerprint").NotEmpty(),
		field.Bytes("private_key").Sensitive(),
		field.Int64("created_at"),
	}
}

func (SSHKey) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("account", account.Account.Type).Ref("ssh_keys").Field("account_id").Unique().Required(),
	}
}

func (SSHKey) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "created_at"),
	}
}
