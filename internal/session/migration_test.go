package session

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clara/pkg/appwire"
	"clara/pkg/core"
	"clara/pkg/model"
)

func TestMigrateLegacySQLiteSessions(t *testing.T) {
	ctx, home, cwd := t.Context(), t.TempDir(), t.TempDir()
	db := legacySessionFixture(t, home)

	const parentID = "session_parent"
	const childID = "session_child"
	const sharedID = "run_shared"
	const activeID = "run_active"
	updated := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	for _, id := range []string{parentID, childID} {
		meta := Meta{ID: id, Project: cwd, Cwd: cwd, Updated: updated, FirstPrompt: "legacy prompt"}
		state := checkpoint{State: core.State{ID: id, Revision: 1}}
		if id == parentID {
			state.State.ActiveRun = activeID
			state.Active = &Turn{ID: activeID, Prompt: "pending prompt"}
		} else {
			meta.Parent = parentID
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO sessions (id, project, cwd, updated_key, metadata, checkpoint)
			VALUES (?, ?, ?, ?, ?, ?)`, id, cwd, cwd, updated.Format(updatedKey), fixtureJSON(t, meta), fixtureJSON(t, state)); err != nil {
			t.Fatal(err)
		}
	}
	before := fixtureJSON(t, []model.Message{model.NewUserMessage("before active run")})
	transcript := fixtureJSON(t, Turn{ID: sharedID, Prompt: "shared prompt"})
	if _, err := db.ExecContext(ctx, `INSERT INTO turns (id, before_messages, transcript) VALUES (?, ?, ?), (?, ?, NULL)`,
		sharedID, []byte(`[]`), transcript, activeID, before); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO session_turns (session_id, position, turn_id) VALUES (?, 0, ?), (?, 0, ?)`,
		parentID, sharedID, childID, sharedID); err != nil {
		t.Fatal(err)
	}
	items, err := ListPage(ctx, home, "", nil)
	if err != nil || len(items) != 2 || items[0].ID != childID || items[1].ID != parentID ||
		items[0].Parent != parentID || !items[1].Updated.Equal(updated) {
		t.Fatalf("migrated listing = %+v, %v", items, err)
	}
	search, err := Search(ctx, home, cwd, "", appwire.SearchQuery{Scope: "project", Query: "shared prompt"})
	if err != nil || len(search.Matches) != 2 || search.Matches[0].SessionID != childID || search.Matches[1].SessionID != parentID {
		t.Fatalf("migrated search = %+v, %v", search, err)
	}
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{parentID, childID} {
		meta, turns, before, err := HistoryPage(ctx, home, id, -1)
		if err != nil || meta.ID != id || len(turns) != 1 || turns[0].ID != sharedID || turns[0].Prompt != "shared prompt" || before != 0 {
			t.Fatalf("migrated history for %s = %+v, %+v, %d, %v", id, meta, turns, before, err)
		}
	}
	parent, err := Open(home, parentID, cwd)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	state, err := parent.Load(ctx, parentID)
	if err != nil || state.Revision != 1 || state.ActiveRun != activeID {
		t.Fatalf("migrated checkpoint = %+v, %v", state, err)
	}
	state.Revision++
	state.ActiveRun = ""
	if err := parent.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	_, turns, _, err := HistoryPage(ctx, home, parentID, -1)
	if err != nil || len(turns) != 2 || turns[0].ID != activeID || turns[1].ID != sharedID {
		t.Fatalf("history after resuming = %+v, %v", turns, err)
	}
	child, err := parent.Fork(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	forked, err := child.Load(ctx, child.Meta().ID)
	if err != nil || len(forked.Messages) != 1 || Text(forked.Messages[0]) != "before active run" {
		t.Fatalf("fork from migrated turn = %+v, %v", forked, err)
	}
	var violations int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil || violations != 0 {
		t.Fatalf("foreign key violations after migration = %d, %v", violations, err)
	}
	var current int
	if err := db.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&current); err != nil || current != version {
		t.Fatalf("schema version changed after reopening: %d to %d, %v", version, current, err)
	}
}

func TestMigrateRejectsNewerLegacySQLiteSchema(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	db := legacySessionFixture(t, home)
	if _, err := db.ExecContext(ctx, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (2, 1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := List(home, ""); err == nil || !strings.Contains(err.Error(), "schema version 2 exceeds supported version 1") {
		t.Fatalf("opening newer legacy schema: %v", err)
	}
}

func legacySessionFixture(t *testing.T, home string) *sql.DB {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, databaseName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db := openFixtureDatabase(t, home)
	ddl, err := os.ReadFile("testdata/legacy-schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), string(ddl)); err != nil {
		t.Fatal(err)
	}
	return db
}

func fixtureJSON(t *testing.T, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
