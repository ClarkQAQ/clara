package code

import (
	"database/sql"
	"encoding/json"
	"fmt"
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
			state.Active = &Turn{ID: activeID, Prompt: "pending prompt", Cells: []Cell{{Kind: "assistant", Text: "published"}},
				StreamedCells: []int{0}, StreamedText: "published", Partial: " tail"}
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
	var archived, active int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*),COUNT(*) FILTER (WHERE turn_id=?) FROM transcript_messages", activeID).Scan(&archived, &active); err != nil || archived != 1 || active != 0 {
		t.Fatalf("before first search: archived %d, active %d, %v", archived, active, err)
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
	if err := parent.RecordInput(activeID, "late prompt"); err != nil {
		t.Fatal(err)
	}
	state.Revision++
	state.ActiveRun = ""
	state.Events = []core.Event{{RunID: activeID, Sequence: 1, Kind: "run.cancelled"}}
	if err := parent.Save(ctx, state); err != nil {
		t.Fatal(err)
	}
	_, turns, _, err := HistoryPage(ctx, home, parentID, -1)
	if err != nil || len(turns) != 2 || turns[0].ID != activeID || turns[1].ID != sharedID {
		t.Fatalf("history after resuming = %+v, %v", turns, err)
	}
	hits, err := parent.Search(ctx, appwire.SearchQuery{Query: "prompt", Occurrences: true})
	if err != nil || len(hits.Matches) != 3 || hits.Matches[1].Snippet != "pending prompt" || hits.Matches[2].Snippet != "late prompt" {
		t.Fatalf("restored checkpoint: %+v, %v", hits, err)
	}
	partial, err := parent.Search(ctx, appwire.SearchQuery{Query: "published", Occurrences: true})
	if err != nil || len(partial.Matches) != 1 || partial.Matches[0].Snippet != "published tail" || partial.Matches[0].Coverage != "partial" {
		t.Fatalf("interrupted checkpoint: %+v, %v", partial, err)
	}
	if err := parent.RecordInput(sharedID, "late shared"); err != nil {
		t.Fatal(err)
	}
	shared, err := parent.Search(ctx, appwire.SearchQuery{Query: "shared", Occurrences: true})
	if err != nil || len(shared.Matches) != 2 || shared.Matches[0].Sequence != search.Matches[1].Sequence || shared.Matches[1].Snippet != "late shared" {
		t.Fatalf("late input on migrated turn: %+v, %v", shared, err)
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

func TestMigrateEmptyAndUnreadableTranscripts(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	db := legacySessionFixture(t, home)
	bodies := []string{"[]", "null", "", `[{"Kind":"user","Text":"lost"}]`, `{"Prompt":"lost"`, `{"Prompt":"lost","Archived":true,"Cells":{}}`}
	seedHistory(t, db, len(bodies)+1)
	if _, err := db.ExecContext(ctx, "PRAGMA user_version = 42"); err != nil {
		t.Fatal(err)
	}
	for i, body := range bodies {
		if _, err := db.ExecContext(ctx, "UPDATE turns SET transcript=? WHERE id=?", []byte(body), fmt.Sprintf("run_%06d", i+1)); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		s, err := Open(home, "session_benchmark", "/project")
		if err != nil {
			t.Fatal(err)
		}
		hits, err := s.Search(ctx, appwire.SearchQuery{Query: "marker"})
		if err != nil || len(hits.Matches) != 1 || !hits.IncompleteHistory {
			t.Fatalf("remaining history: %+v, %v", hits, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		var total, empty, version int
		err = db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE kind='empty' AND role='' AND body='' AND coverage='unknown'),
			(SELECT user_version FROM pragma_user_version) FROM transcript_messages`).Scan(&total, &empty, &version)
		if err != nil || total != len(bodies)+1 || empty != len(bodies) || version != 42 {
			t.Fatalf("imported %d messages, %d placeholders, user_version %d: %v", total, empty, version, err)
		}
	}
	for i, body := range bodies {
		id := fmt.Sprintf("run_%06d", i+1)
		var stored []byte
		if err := db.QueryRowContext(ctx, "SELECT transcript FROM turns WHERE id=?", id).Scan(&stored); err != nil || string(stored) != body {
			t.Fatalf("transcript %s changed to %q: %v", id, stored, err)
		}
		// JSON null already decodes as a zero-valued Turn.
		if _, err := HistoryTurn(ctx, home, "session_benchmark", id); (err == nil) != (body == "null") {
			t.Fatalf("display transcript %s: %v", id, err)
		}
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

func legacySessionFixture(t testing.TB, home string) *sql.DB {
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

func fixtureJSON(t testing.TB, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestMigrateMixedHistory(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	const id, project = "session_mixed", "/project"
	s := New(home, Meta{Project: project, Cwd: project})
	defer s.Close()
	state := core.State{ID: id}
	add := func(run, prompt string) {
		state.ActiveRun = run
		state.Messages = append(state.Messages, model.NewUserMessage(prompt))
		saveArchiveState(t, s, &state)
		state.ActiveRun = ""
		saveArchiveState(t, s, &state)
	}
	add("run_a", "marker old")
	add("run_b", strings.Repeat("文", 90000)+"marker new")
	anchor, err := s.LatestUserMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	query := appwire.SearchQuery{Query: "文文", Occurrences: true}
	head, err := s.Search(ctx, query)
	if err != nil || head.NextOccurrence == nil {
		t.Fatalf("original cursor: %+v, %v", head, err)
	}
	query.After = head.NextOccurrence
	add("run_c", "Follow-up")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Before upgrade only the middle turn has been indexed. Its original
	// extends beyond the display transcript and its saved position must survive.
	db := openFixtureDatabase(t, home)
	if _, err := db.ExecContext(ctx, "DELETE FROM transcript_messages WHERE turn_id <> 'run_b'; DELETE FROM code_data_migrations"); err != nil {
		t.Fatal(err)
	}
	file := Attachment{Hash: strings.Repeat("a", 64), Filename: "missing.png", MediaType: "image/png"}
	for _, turn := range []Turn{
		{ID: "run_a", Prompt: "marker old", Attachments: []Attachment{file}},
		{ID: "run_c", Prompt: "Follow-up", Cells: []Cell{{Kind: "assistant", Text: "marker clipped" + displayTruncatedSuffix, QuestionItemID: "question"}}},
	} {
		if _, err := db.ExecContext(ctx, "UPDATE turns SET transcript=? WHERE id=?", fixtureJSON(t, turn), turn.ID); err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := Open(home, id, project)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	tail, err := reopened.Search(ctx, query)
	if err != nil || len(tail.Matches) != searchPageSize || tail.Matches[0].Sequence != anchor.Sequence || tail.Matches[0].Offset != searchPageSize {
		t.Fatalf("resumed search: %+v, %v", tail, err)
	}
	for range 2 {
		page, err := reopened.Search(ctx, appwire.SearchQuery{Query: "marker", Occurrences: true})
		if err != nil || !page.IncompleteHistory || len(page.Matches) != 3 || page.Matches[0].Coverage != "truncated" ||
			page.Matches[1].Coverage != "complete" || page.Matches[1].Sequence != anchor.Sequence || page.Matches[2].Coverage != "unknown" {
			t.Fatalf("mixed history: %+v, %v", page, err)
		}
		question := readOriginal(t, reopened, page.Matches[0].Position()).Message
		if question.Kind != "question" || len(question.QuestionItemIDs) != 1 || question.QuestionItemIDs[0] != "question" {
			t.Fatalf("missing question: %+v", question)
		}
		old := readOriginal(t, reopened, page.Matches[2].Position()).Message
		missing := file.Reference()
		missing.Unavailable = true
		if len(old.Attachments) != 1 || old.Attachments[0] != missing {
			t.Fatalf("missing attachment reference: %+v", old)
		}
		anchor.Offset = 90000
		if got := readOriginal(t, reopened, anchor).Message.Text; got != "marker new" {
			t.Fatalf("original tail: %q", got)
		}
	}
}

func TestTranscriptMigrationResumesAfterFailedBatch(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	db, err := openDatabase(ctx, home, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw := openFixtureDatabase(t, home)
	const turns = 2*archiveBatchSize + 1
	seedHistory(t, raw, turns)
	if _, err := raw.ExecContext(ctx, fmt.Sprintf(`DELETE FROM code_data_migrations;
		CREATE TRIGGER interrupt BEFORE INSERT ON transcript_messages WHEN NEW.turn_id = 'run_%06d'
		BEGIN SELECT RAISE(ABORT, 'interrupted archive'); END`, archiveBatchSize+2)); err != nil {
		t.Fatal(err)
	}
	if _, err := ListPage(ctx, home, "", nil); err == nil || !strings.Contains(err.Error(), "interrupted archive") {
		t.Fatalf("failed migration: %v", err)
	}
	check := func(wantCount, wantVersion int) {
		t.Helper()
		var total, distinct, version int
		err := raw.QueryRowContext(ctx, "SELECT count(*), count(DISTINCT turn_id), (SELECT COALESCE(MAX(version), 0) FROM code_data_migrations) FROM transcript_messages").Scan(&total, &distinct, &version)
		if err != nil || total != wantCount || distinct != total || version != wantVersion {
			t.Fatalf("messages=%d, distinct=%d, version=%d, err=%v", total, distinct, version, err)
		}
	}
	check(archiveBatchSize, 0)
	if _, err := raw.ExecContext(ctx, "DROP TRIGGER interrupt"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 3)
	for range cap(done) {
		go func() {
			_, err := ListPage(ctx, home, "", nil)
			done <- err
		}()
	}
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	check(turns, archiveVersion)
}

func seedHistory(t testing.TB, db *sql.DB, n int) {
	t.Helper()
	const id, cwd = "session_benchmark", "/project"
	meta := Meta{ID: id, Project: cwd, Cwd: cwd}
	state := checkpoint{State: core.State{ID: id, Revision: 1}}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO sessions (id,project,cwd,updated_key,metadata,checkpoint)
		VALUES (?,?,?,?,?,?)`, id, cwd, cwd, meta.Updated.Format(updatedKey), fixtureJSON(t, meta), fixtureJSON(t, state)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `WITH RECURSIVE indices(i) AS (
		VALUES (1) UNION ALL SELECT i+1 FROM indices WHERE i < ?
	) INSERT INTO turns (id,before_messages,transcript)
	SELECT printf('run_%06d',i), '[]', json_object('ID',printf('run_%06d',i),'Prompt','marker 数据') FROM indices`, n); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO session_turns (session_id,position,turn_id)
		SELECT ?, row_number() OVER (ORDER BY id)-1, id FROM turns`, id); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkHistoryUpgrade(b *testing.B) {
	const searches = 10
	var firstOpen, firstSearch, reopen, repeat time.Duration
	for range b.N {
		b.StopTimer()
		home := b.TempDir()
		db := legacySessionFixture(b, home)
		seedHistory(b, db, 512)
		if err := db.Close(); err != nil {
			b.Fatal(err)
		}
		open := func() *Store {
			s, err := Open(home, "session_benchmark", "/project")
			if err != nil {
				b.Fatal(err)
			}
			return s
		}
		search := func(s *Store) {
			page, err := s.Search(b.Context(), appwire.SearchQuery{Query: "marker", Occurrences: true})
			if err != nil || len(page.Matches) != searchPageSize {
				b.Fatalf("history search: %d matches, %v", len(page.Matches), err)
			}
		}
		b.StartTimer()
		start := time.Now()
		s := open()
		firstOpen += time.Since(start)
		start = time.Now()
		search(s)
		firstSearch += time.Since(start)
		if err := s.Close(); err != nil {
			b.Fatal(err)
		}
		start = time.Now()
		s = open()
		reopen += time.Since(start)
		start = time.Now()
		for range searches {
			search(s)
		}
		repeat += time.Since(start)
		if err := s.Close(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(firstOpen.Microseconds())/float64(b.N), "µs/first-open")
	b.ReportMetric(float64(firstSearch.Microseconds())/float64(b.N), "µs/first-search")
	b.ReportMetric(float64(reopen.Microseconds())/float64(b.N), "µs/reopen")
	b.ReportMetric(float64(repeat.Microseconds())/float64(b.N*searches), "µs/search")
}
