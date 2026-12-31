package blob

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	ent "clara/ent/cloud"
)

//go:embed defaults/chat.md
var defaultChatInstructions []byte

//go:embed defaults/agent.md
var defaultAgentInstructions []byte

func accountDefault(scope Scope, defaultBody []byte) []byte {
	if body, ok := accountTemplates[string(scope)]; ok {
		return body
	}
	return defaultBody
}

var instructionDefaults = map[Scope][]byte{
	Instructions:         accountDefault(Instructions, defaultChatInstructions),
	ResidentInstructions: accountDefault(ResidentInstructions, defaultAgentInstructions),
}

// DefaultInstructions returns the new-account template for an instruction scope.
func DefaultInstructions(scope Scope) string {
	return string(instructionDefaults[scope])
}

// WriteAccountWithDefaults creates a new account and its default files in one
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
			for _, item := range []struct {
				scope Scope
				path  string
				body  []byte
			}{
				{Instructions, InstructionsPath, instructionDefaults[Instructions]},
				{ResidentInstructions, InstructionsPath, instructionDefaults[ResidentInstructions]},
				{HomeGreetings, HomeGreetingsPath, defaultHomeGreetings},
			} {
				if err := s.Scope(item.scope).writeDefaultFile(ctx, tx, account, item.path, item.body, fileEntry{}, &uploads); err != nil {
					return fmt.Errorf("create default %s: %w", item.scope, err)
				}
			}
			return nil
		}, func(err error) error {
			return s.cleanupFailedUploads(ctx, err, uploads)
		}
}

func (s *ScopedStore) writeDefaultFile(ctx context.Context, tx *ent.Tx, account, name string, body []byte, previous fileEntry, uploads *[]string) error {
	now := time.Now()
	digest, err := s.putBlob(ctx, tx, body, now.UnixMilli(), uploads)
	if err != nil {
		return err
	}
	entry := fileEntry{
		Entry:  Entry{Path: name, Mode: 0600, Modified: now},
		id:     previous.id,
		digest: &digest,
		header: documentHeader(body),
	}
	if previous.id == 0 {
		return s.createFiles(ctx, tx, account, []fileEntry{entry})
	}
	if err := s.overwriteFile(ctx, tx, entry, previous.header, true); err != nil {
		return err
	}
	if previous.digest != nil && *previous.digest != digest {
		return s.releaseBlobs(ctx, tx, []string{*previous.digest}, now.UnixMilli())
	}
	return nil
}
