package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	ent "clara/ent/cloud"
	"clara/ent/cloud/tooloutput"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/util/id"
)

type conversationOutputs struct {
	db           *store.Store
	conversation string
}

func (o conversationOutputs) Put(ctx context.Context, text string) (string, error) {
	ctx = store.WithoutDebugLogging(ctx)
	ref := id.New("output")
	err := o.db.Write(ctx, func(tx *ent.Tx) error {
		return tx.ToolOutput.Create().SetID(ref).SetConversationID(o.conversation).SetContent([]byte(text)).Exec(ctx)
	})
	if err != nil {
		return "", err
	}
	return ref, nil
}

func (o conversationOutputs) Get(ctx context.Context, ref string) (string, error) {
	if strings.HasPrefix(ref, reportOutputPrefix) {
		return readReportOutput(ctx, o.db.Client, o.conversation, ref)
	}
	row, err := o.db.ToolOutput.Query().Where(tooloutput.IDEQ(ref), tooloutput.ConversationIDEQ(o.conversation)).
		Only(store.WithoutDebugLogging(ctx))
	if ent.IsNotFound(err) {
		return "", errors.New("saved output not found in this conversation")
	}
	if err != nil {
		return "", err
	}
	return string(row.Content), nil
}

// Use the same immutable reference if a retry rebuilds a long path list or image note.
// During receive, the manifest and the delivered input commit together.
func (s *Service) attachmentDetails(ctx context.Context, tx *ent.Tx, conversation, label, text string) (string, error) {
	// A JSON control byte may occupy six bytes in the serialized prompt window.
	if len(text) <= min(s.Blobs.Limits().OutputBytes, core.MaxContextStateBytes/6) {
		return text, nil
	}
	ctx = store.WithoutDebugLogging(ctx)
	ref := fmt.Sprintf("output_%x", sha256.Sum256([]byte(conversation+"\x00"+text)))
	save := func(tx *ent.Tx) error {
		return tx.ToolOutput.Create().SetID(ref).SetConversationID(conversation).SetContent([]byte(text)).
			OnConflictColumns(tooloutput.FieldID).Ignore().Exec(ctx)
	}
	var err error
	if tx != nil {
		err = save(tx)
	} else {
		err = s.DB.Write(ctx, save)
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("\n%s (%d bytes). In codemode, use return await tools.read_output({\"ref\":%q,\"offset\":0}) to read the complete list.", label, len(text), ref), nil
}
