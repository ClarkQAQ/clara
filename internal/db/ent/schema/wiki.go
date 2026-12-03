package schema

import (
	"encoding/json"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type WikiSpace struct{ ent.Schema }

func (WikiSpace) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("owner_id").Immutable(),
		field.Int64("storage_node_id").Default(0),
		field.String("name"),
		field.String("description"),
		field.Int64("metadata_revision").Default(0),
		field.Int64("created_at").Immutable(),
		field.Int64("updated_at"),
		field.Int64("deleted_at").Default(0),
	}
}

func (WikiSpace) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("owner", Account.Type).Field("owner_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WikiSpace) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("owner_id", "deleted_at", "id"),
		index.Fields("storage_node_id"),
		index.Fields("deleted_at"),
	}
}

type WikiMember struct{ ent.Schema }

func (WikiMember) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("space_id").Immutable(),
		field.String("account_id").Immutable(),
		field.String("role"),
		field.Int64("created_at").Immutable(),
		field.Int64("joined_at").Default(0),
	}
}

func (WikiMember) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("space", WikiSpace.Type).Field("space_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("account", Account.Type).Field("account_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WikiMember) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("space_id", "account_id").Unique(),
		index.Fields("account_id", "joined_at", "id"),
	}
}

type WikiPage struct{ ent.Schema }

func (WikiPage) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("space_id").Immutable(),
		field.String("parent_id").Default(""),
		field.String("title"),
		field.String("description"),
		field.JSON("tags", []string{}),
		field.JSON("document", json.RawMessage{}),
		field.Int64("revision").Default(0),
		field.Int64("metadata_revision").Default(0),
		field.Int64("created_at").Immutable(),
		field.Int64("updated_at"),
		field.Int64("deleted_at").Default(0),
	}
}

func (WikiPage) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("space", WikiSpace.Type).Field("space_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WikiPage) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("space_id", "deleted_at", "parent_id", "id"),
		index.Fields("space_id", "deleted_at", "id"),
		index.Fields("deleted_at"),
	}
}

type WikiRevision struct{ ent.Schema }

func (WikiRevision) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("page_id").Immutable(),
		field.String("author_id").Immutable(),
		field.String("author_name").Default("").Immutable(),
		field.String("operation_id").Immutable(),
		field.String("request_hash").Immutable(),
		field.String("client_id").Immutable(),
		field.String("kind").Default("edit").Immutable(),
		field.Bool("listed").Default(true),
		field.Int64("grouped_at").Default(0).Immutable(),
		field.Int64("base_revision").Immutable(),
		field.Int64("revision").Immutable(),
		field.JSON("steps", []json.RawMessage{}),
		field.Int64("created_at").Immutable(),
	}
}

func (WikiRevision) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("page", WikiPage.Type).Field("page_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WikiRevision) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("page_id", "operation_id").Unique(),
		index.Fields("page_id", "revision").Unique(),
		index.Fields("page_id", "listed", "revision"),
	}
}

type WikiComment struct{ ent.Schema }

func (WikiComment) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("page_id").Immutable(),
		field.String("parent_id").Default("").Immutable(),
		field.String("author_id").Immutable(),
		field.String("author_name").Immutable(),
		field.Text("body"),
		field.Bool("resolved").Default(false),
		field.Int64("created_at").Immutable(),
	}
}

func (WikiComment) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("page", WikiPage.Type).Field("page_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WikiComment) Indexes() []ent.Index {
	return []ent.Index{index.Fields("page_id", "id")}
}

type WikiAttachment struct{ ent.Schema }

func (WikiAttachment) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty(),
		field.String("page_id").Immutable(),
		field.String("name").Immutable(),
		field.String("media_type"),
		field.Int64("size"),
		field.Int64("created_at").Immutable(),
	}
}

func (WikiAttachment) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("page", WikiPage.Type).Field("page_id").Unique().Required().Immutable().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (WikiAttachment) Indexes() []ent.Index {
	return []ent.Index{index.Fields("page_id", "id")}
}
