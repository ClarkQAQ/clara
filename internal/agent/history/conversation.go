package history

import (
	"context"
	"encoding/json"

	ent "clara/ent/cloud"
	"clara/ent/cloud/agentcontext"
	"clara/ent/cloud/message"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

type HistorySource struct {
	Window  prompt.Window
	Version int64
	History []model.Message
}

func ReadHistory(ctx context.Context, tx *ent.Tx, conversation string) (HistorySource, error) {
	value, err := WorkingContext(ctx, tx.Client(), conversation)
	if err != nil {
		return HistorySource{}, err
	}
	source := HistorySource{Version: value.Version}
	if err := json.Unmarshal(value.History, &source.History); err != nil {
		return source, err
	}
	source.History = RemoveLegacyPrompt(source.History)
	window, err := prompt.LoadWindow(value.PromptWindow)
	if err != nil {
		return HistorySource{}, err
	}
	if window.Matches(source.History) {
		source.Window = window
	}
	return source, nil
}

func WorkingContext(ctx context.Context, client *ent.Client, conversation string) (*ent.AgentContext, error) {
	return client.AgentContext.Query().Where(agentcontext.ConversationIDEQ(conversation)).Only(ctx)
}

func LatestMessageSequence(ctx context.Context, client *ent.Client, conversation string) (int64, error) {
	sequence, err := client.Message.Query().Where(message.ConversationIDEQ(conversation)).
		Order(ent.Desc(message.FieldID)).FirstID(ctx)
	if ent.IsNotFound(err) {
		return 0, nil
	}
	return sequence, err
}
