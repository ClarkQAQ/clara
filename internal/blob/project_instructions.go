package blob

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"clara-cloud/internal/db"
)

func (kind Scope) virtualTextFile() bool {
	return kind == Instructions || kind == Memory || kind == ProjectInstructions
}

func ProjectInstructionsFile(project string) string {
	return "/" + project + InstructionsPath
}

func validProjectInstructionsFile(name string) bool {
	project, ok := strings.CutSuffix(strings.TrimPrefix(name, "/"), InstructionsPath)
	return ok && project != "" && !strings.Contains(project, "/")
}

func (s *storage) migrateProjectInstructions(ctx context.Context, conversations *db.Store) error {
	for {
		var account, project, body string
		err := conversations.QueryRowContext(ctx, `SELECT g.account_id, m.project_id, m.body
			FROM project_instruction_migrations m JOIN sidebar_groups g ON g.id=m.project_id
			ORDER BY m.project_id LIMIT 1`).Scan(&account, &project, &body)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.migrateProjectInstruction(ctx, account, project, body); err != nil {
			return fmt.Errorf("migrate project instructions: %w", err)
		}
	}
}

func (s *storage) migrateProjectInstruction(ctx context.Context, account, project, body string) error {
	name := ProjectInstructionsFile(project)
	if !validProjectInstructionsFile(name) {
		return fs.ErrInvalid
	}
	now := time.Now().UnixMilli()
	digest, err := s.putBlob(ctx, []byte(body), now)
	if err != nil {
		return err
	}
	scope := &ScopedStore{storage: s, kind: ProjectInstructions}
	return s.db.Atomic(ctx, []db.Module{db.Conversations}, func(tx *sql.Tx) error {
		// Grandfather existing rules even when the account is already at its quota.
		if _, err := scope.insert(ctx, tx, account, name, digest, 0600, now, " ON CONFLICT DO NOTHING"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM conversations.project_instruction_migrations WHERE project_id=?", project)
		return err
	})
}

// DeleteProjectInstructions is used by the project deletion transaction, which attaches files.
func DeleteProjectInstructions(ctx context.Context, tx *sql.Tx, account, project string) error {
	name := ProjectInstructionsFile(project)
	if !validProjectInstructionsFile(name) {
		return fs.ErrInvalid
	}
	if _, err := tx.ExecContext(ctx, `UPDATE files.blobs SET touched_at=? WHERE digest IN (
		SELECT digest FROM files.special_files WHERE account_id=? AND kind=? AND path=?)`,
		time.Now().UnixMilli(), account, ProjectInstructions, name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM files.special_files WHERE account_id=? AND kind=? AND path=?", account, ProjectInstructions, name)
	return err
}
