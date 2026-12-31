package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
)

func ExtendConversation() []ent.Edge {
	return []ent.Edge{
		edge.To("tool_outputs", ToolOutput.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("run_usage", AgentContextRunUsage.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("agent_contexts", AgentContext.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("context_operations", ContextOperation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("conversation_title_jobs", ConversationTitleJob.Type).Unique().Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("delegations", Delegation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("events", Event.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("question_waits", QuestionWait.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("queue_operations", QueueOperation.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("submissions", Submission.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("runs", Run.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func ExtendMessage() []ent.Edge {
	return []ent.Edge{
		edge.To("conversation_title_jobs", ConversationTitleJob.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("turn_inputs", TurnInput.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
