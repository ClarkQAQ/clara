package workspace

import (
	"context"

	ent "clara/ent/cloud"
	conv "clara/ent/cloud/conversation"
	"clara/ent/cloud/run"
	"clara/internal/selected/chat/cloud/host"
	turnstate "clara/internal/selected/chat/cloud/turn"
)

func AuthorizeManagement(ctx context.Context, client *ent.Client, j turnstate.Job) error {
	if j.Kind == "ordinary" {
		return RequireSharedMemory(ctx, client, j.Account, j.Conversation)
	}
	if err := host.RequirePersonalAgent(ctx, client, j.Account); err != nil {
		return err
	}
	_, err := client.Run.Query().Where(run.IDEQ(j.Turn), run.ConversationIDEQ(j.Conversation), run.KindEQ(run.KindClara),
		run.StateEQ(run.StateRunning), run.HasConversationWith(conv.AccountIDEQ(j.Account), conv.HasResidentAgents())).OnlyID(ctx)
	return err
}
