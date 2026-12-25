package code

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
		items[0].Questions != nil || items[0].Parent != parentID || !items[1].Updated.Equal(updated) {
		t.Fatalf("migrated listing = %+v, %v", items, err)
	}
	search, err := Search(ctx, home, cwd, "", appwire.SearchQuery{Scope: "project", Query: "shared prompt"})
	if err != nil || len(search.Matches) != 2 || !search.IncompleteHistory || search.Matches[0].Coverage != "unknown" || search.Matches[0].SessionID != childID || search.Matches[1].SessionID != parentID {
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

func TestArchiveAcrossLegacyWriterRoundTrip(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	const id, project = "session_compat", "/project"
	meta := Meta{ID: id, Project: project, Cwd: project, FirstPrompt: "marker old"}
	state := core.State{ID: id}
	// A legacy writer knows only the original columns and display transcript.
	legacyWrite := func(db *sql.DB, position int, turn Turn) {
		t.Helper()
		state.Revision++
		state.Messages = []model.Message{model.NewUserMessage(turn.Prompt)}
		if _, err := db.ExecContext(ctx, `INSERT INTO sessions (id,project,cwd,updated_key,metadata,checkpoint)
			VALUES (?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET metadata=excluded.metadata,checkpoint=excluded.checkpoint`,
			id, project, project, meta.Updated.Format(updatedKey), fixtureJSON(t, meta), fixtureJSON(t, checkpoint{State: state})); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO turns (id,before_messages,transcript) VALUES (?,?,?)", turn.ID, []byte("[]"), fixtureJSON(t, turn)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO session_turns (session_id,position,turn_id) VALUES (?,?,?)", id, position, turn.ID); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	legacyWrite(legacySessionFixture(t, home), 0, Turn{ID: "run_a", Prompt: meta.FirstPrompt})
	s, err := Open(home, id, project)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state.ActiveRun = "run_b"
	state.Messages = append(state.Messages, model.NewUserMessage(strings.Repeat("文", 90000)+"marker new"))
	saveArchiveState(t, s, &state)
	state.ActiveRun = ""
	saveArchiveState(t, s, &state)
	anchor, err := s.LatestUserMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	db := openFixtureDatabase(t, home)
	var oldDisplay []byte
	if err := db.QueryRowContext(ctx, `SELECT t.transcript FROM session_turns st JOIN turns t ON t.id=st.turn_id WHERE st.session_id=? AND st.position=1`, id).Scan(&oldDisplay); err != nil || strings.Contains(string(oldDisplay), "marker new") {
		t.Fatalf("legacy display read: %v", err)
	}
	legacyWrite(db, 2, Turn{ID: "run_c", Prompt: "Follow-up", Cells: []Cell{{Kind: "assistant", Text: "marker clipped" + displayTruncatedSuffix}}})
	reopened, err := Open(home, id, project)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for range 2 {
		page, err := reopened.Search(ctx, appwire.SearchQuery{Query: "marker", Occurrences: true})
		if err != nil || !page.IncompleteHistory || len(page.Matches) != 3 || page.Matches[0].Coverage != "truncated" ||
			page.Matches[1].Coverage != "complete" || page.Matches[1].Sequence != anchor.Sequence || page.Matches[2].Coverage != "unknown" {
			t.Fatalf("legacy round trip: %+v, %v", page, err)
		}
		if got := readOriginal(t, reopened, page.Matches[1].Position()).Message.Text; got != "marker new" {
			t.Fatalf("original tail: %q", got)
		}
	}
}
