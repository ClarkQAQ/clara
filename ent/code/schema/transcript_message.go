package schema

import (
	"clara/pkg/appwire"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type TranscriptMessage struct{ ent.Schema }

func (TranscriptMessage) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id"),
		field.String("turn_id"),
		field.String("role"),
		field.String("kind"),
		field.String("body"),
		field.String("coverage"),
		field.JSON("question_item_ids", []string{}).Optional(),
		field.JSON("attachments", []appwire.Attachment{}).Optional(),
	}
}

func (TranscriptMessage) Edges() []ent.Edge {
	return []ent.Edge{edge.To("turn", Turn.Type).Field("turn_id").Unique().Required().Annotations(entsql.OnDelete(entsql.Cascade))}
}

func (TranscriptMessage) Indexes() []ent.Index {
	return []ent.Index{index.Fields("turn_id", "id")}
}
