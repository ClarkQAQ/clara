package activity

import (
	"context"
	"crypto/sha256"
	"fmt"

	ent "clara/ent/cloud"
	"clara/ent/cloud/tooloutput"
	store "clara/internal/store/cloud"
)

// Use the same immutable reference if a retry rebuilds a long path list or image note.
// During receive, the manifest and the delivered input commit together.
func (s *Service) AttachmentDetails(ctx context.Context, tx *ent.Tx, conversation, label, text string) (string, error) {
	if len(text) <= s.Blobs.Limits().OutputBytes {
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
	return fmt.Sprintf("\n%s (%d bytes). In codemode, use return await tools.read({\"ref\":%q,\"byte_offset\":0}) to read the complete list.", label, len(text), ref), nil
}
