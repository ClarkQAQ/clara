package events

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/contextoperation"
	"clara/ent/cloud/predicate"
)

func ContextOperationRunning(ctx context.Context, client *ent.Client, conversation string) (bool, error) {
	return client.ContextOperation.Query().Where(contextoperation.ConversationIDEQ(conversation),
		ActiveContextOperationState()).Exist(ctx)
}

func ActiveContextOperationState() predicate.ContextOperation {
	return contextoperation.StateIn(contextoperation.StateRunning, contextoperation.StateStopping)
}

func ManualContextOperation(conversation string) []predicate.ContextOperation {
	return []predicate.ContextOperation{contextoperation.ConversationIDEQ(conversation), contextoperation.TurnIDEQ(""),
		ActiveContextOperationState()}
}
