package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
)

func ExtendAccount() []ent.Edge {
	return []ent.Edge{
		edge.To("resident_agents", ResidentAgent.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func ExtendConversation() []ent.Edge {
	return []ent.Edge{
		edge.To("resident_agents", ResidentAgent.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func ExtendMessage() []ent.Edge {
	return []ent.Edge{
		edge.To("clara_message_reactions", ClaraMessageReaction.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func ExtendRun() []ent.Edge {
	return []ent.Edge{
		edge.To("clara_message_reaction_calls", ClaraMessageReactionCall.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
