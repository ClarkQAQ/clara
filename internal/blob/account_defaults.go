package blob

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	"clara/internal/db/ent"
)

//go:embed defaults/chat.md
var defaultChatInstructions []byte

//go:embed defaults/agent.md
var defaultAgentInstructions []byte

// WriteAccountWithDefaults creates a new account and its instruction files in one
// transaction. The callback returns an empty ID when it uses an existing account.
func (s *Store) WriteAccountWithDefaults(ctx context.Context, create func(*ent.Tx) (string, error)) error {
	addDefaults, complete := s.AccountDefaults(ctx)
	err := s.db.Write(ctx, func(tx *ent.Tx) error {
		if err := s.db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		account, err := create(tx)
		if err != nil || account == "" {
			return err
		}
		return addDefaults(tx, account)
	})
	return complete(err)
}

// AccountDefaults writes defaults within the caller's transaction. Call complete
// after the transaction finishes to remove any uploads left by a rollback.
func (s *Store) AccountDefaults(ctx context.Context) (addDefaults func(*ent.Tx, string) error, complete func(error) error) {
	var uploads []string
	return func(tx *ent.Tx, account string) error {
			now := time.Now()
			for _, instructions := range []struct {
				scope Scope
				body  []byte
			}{
				{Instructions, defaultChatInstructions},
				{ResidentInstructions, defaultAgentInstructions},
			} {
				digest, err := s.putBlob(ctx, tx, instructions.body, now.UnixMilli(), &uploads)
				if err != nil {
					return fmt.Errorf("store default %s: %w", instructions.scope, err)
				}
				entry := fileEntry{
					Entry:  Entry{Path: InstructionsPath, Mode: 0600, Modified: now},
					digest: &digest,
					text:   searchableBytes(instructions.body),
				}
				if err := s.Scope(instructions.scope).createFiles(ctx, tx, account, []fileEntry{entry}); err != nil {
					return fmt.Errorf("create default %s: %w", instructions.scope, err)
				}
			}
			return nil
		}, func(err error) error {
			return s.cleanupFailedUploads(ctx, err, uploads)
		}
}
