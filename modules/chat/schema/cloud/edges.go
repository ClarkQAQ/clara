package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
)

func ExtendAccount() []ent.Edge {
	return []ent.Edge{
		edge.To("conversation_create_requests", ConversationCreateRequest.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("conversations", Conversation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("sidebar_groups", SidebarGroup.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("sidebar_versions", SidebarVersion.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
