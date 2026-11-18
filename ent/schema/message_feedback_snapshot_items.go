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

type MessageFeedbackSnapshotItem struct {
	ent.Schema
}

func (MessageFeedbackSnapshotItem) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("message_feedback_snapshot_items")}
}

func (MessageFeedbackSnapshotItem) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.Int64("feedback_id"),
		field.Int64("position"),
		field.String("turn_id"),
		field.Int64("created_at"),
		field.Enum("kind").Values("message", "tool"),
		field.JSON("body", json.RawMessage{}),
	}
}

func (MessageFeedbackSnapshotItem) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("feedback", MessageFeedback.Type).Ref("message_feedback_snapshot_items").Field("feedback_id").Unique().Required(),
	}
}

func (MessageFeedbackSnapshotItem) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("feedback_id", "position").Unique(),
	}
}
