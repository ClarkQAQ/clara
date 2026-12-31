package calendar

import (
	"context"

	ent "clara/ent/cloud"
)

type API interface {
	Create(ctx context.Context, account, operationID string, data EntryData) (Mutation, error)
	Delete(ctx context.Context, account, operationID, id string, version int64) (Mutation, error)
	Get(ctx context.Context, account, id string) (Entry, error)
	GetSettings(ctx context.Context, account string) (Settings, error)
	List(ctx context.Context, account string, input ListQuery) (Page, error)
	RecoverMutation(ctx context.Context, account, operationID string) (Mutation, error)
	RecoverMutationWithClient(ctx context.Context, client *ent.Client, account, operationID string) (Mutation, error)
	SetCompleted(ctx context.Context, account, operationID, id string, version int64, completed bool) (Mutation, error)
	Update(ctx context.Context, account, operationID, id string, version int64, data EntryData) (Mutation, error)
	UpdateSettings(ctx context.Context, account string, version int64, timezone string, showLunar bool) (Settings, error)
}
