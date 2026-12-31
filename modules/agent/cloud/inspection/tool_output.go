package inspection

import (
	"context"
	"errors"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/tooloutput"
	"clara/internal/selected/channels/agent"
	msgcontract "clara/internal/selected/channels/agent/contract"
	store "clara/internal/store/cloud"
	"clara/pkg/util/id"
)

type Outputs struct {
	DB           *store.Store
	Conversation string
}

func (o Outputs) Put(ctx context.Context, text string) (string, error) {
	ctx = store.WithoutDebugLogging(ctx)
	ref := id.New("output")
	err := o.DB.Write(ctx, func(tx *ent.Tx) error {
		return tx.ToolOutput.Create().SetID(ref).SetConversationID(o.Conversation).SetContent([]byte(text)).Exec(ctx)
	})
	if err != nil {
		return "", err
	}
	return ref, nil
}

func (o Outputs) Get(ctx context.Context, ref string) (string, error) {
	if strings.HasPrefix(ref, msgcontract.ReportOutputPrefix) {
		return messaging.ReadReportOutput(ctx, o.DB.Client, o.Conversation, ref)
	}
	row, err := o.DB.ToolOutput.Query().Where(tooloutput.IDEQ(ref), tooloutput.ConversationIDEQ(o.Conversation)).
		Only(store.WithoutDebugLogging(ctx))
	if ent.IsNotFound(err) {
		return "", errors.New("saved output not found in this conversation")
	}
	if err != nil {
		return "", err
	}
	return string(row.Content), nil
}
