package schema

import (
	account "clara/internal/selected/account/schema/cloud"
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ArchiveJob struct{ ent.Schema }

func (ArchiveJob) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(), field.String("account_id").Immutable(),
		field.String("operation").Immutable(), field.String("target").Default(""),
		field.String("name"), field.String("state"), field.String("policy").Default(""),
		field.Int64("processed").Default(0), field.Int64("total").Default(0), field.Int64("bytes").Default(0),
		field.Int64("conflicts").Default(0), field.String("reason").Default(""),
		field.Int64("created_at"), field.Int64("updated_at"), field.Int64("expires_at").Default(0),
		field.Bool("cleared").Default(false),
	}
}
func (ArchiveJob) Edges() []ent.Edge {
	return []ent.Edge{edge.To("account", account.Account.Type).Field("account_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade))}
}
func (ArchiveJob) Indexes() []ent.Index {
	return []ent.Index{index.Fields("account_id", "id"), index.Fields("state", "updated_at")}
}

type ArchiveObject struct{ ent.Schema }

func (ArchiveObject) Fields() []ent.Field {
	return []ent.Field{field.String("job_id").Immutable(), field.String("digest").Immutable()}
}
func (ArchiveObject) Edges() []ent.Edge {
	return []ent.Edge{edge.To("job", ArchiveJob.Type).Field("job_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade))}
}
func (ArchiveObject) Indexes() []ent.Index {
	return []ent.Index{index.Fields("job_id", "digest").Unique(), index.Fields("digest")}
}
