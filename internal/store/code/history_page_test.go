package code

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"clara/pkg/appwire"
)

func TestHistoryPageUsesTranscriptPositionAndLimits(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	db, err := openDatabase(ctx, home, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const sessionID = "session_history_page"
	var changes []appwire.ModelChange
	for _, after := range []int{1, 20, 21} {
		changes = append(changes, appwire.ModelChange{AfterTurn: after, TurnID: fmt.Sprintf("run_%02d", 21-after), Current: appwire.Selection{Model: "b"}})
	}
	changes = append(changes, appwire.ModelChange{AfterTurn: 22, TurnID: "run_active", Current: appwire.Selection{Model: "c"}})
	if err := db.Session.Create().SetID(sessionID).SetProject("/project").SetCwd("/project").SetUpdatedKey("").
		SetMetadata([]byte(`{"ID":"session_history_page"}`)).SetCheckpoint([]byte("invalid checkpoint")).SetModelChanges(changes).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for i := range 22 {
		runID := fmt.Sprintf("run_%02d", 21-i)
		turn := Turn{ID: runID}
		if i == 21 {
			turn.Cells = []Cell{{Kind: "assistant", Text: strings.Repeat("x", 2<<20)}}
		}
		transcript, err := json.Marshal(turn)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Turn.Create().SetID(runID).SetBeforeMessages([]byte("[]")).SetTranscript(transcript).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.SessionTurn.Create().SetSessionID(sessionID).SetTurnID(runID).SetPosition(i).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	meta, turns, before, err := HistoryPage(ctx, home, sessionID, -1)
	if err != nil || meta.ID != sessionID || len(turns) != 1 || turns[0].ID != "run_00" || before != 21 {
		t.Fatalf("first page: %s, %d turns, before %d, %v", meta.ID, len(turns), before, err)
	}
	if !slices.Equal(meta.ModelChanges, changes[2:]) {
		t.Fatalf("first page changes: %+v", meta.ModelChanges)
	}
	meta, turns, before, err = HistoryPage(ctx, home, sessionID, before)
	if err != nil || len(turns) != 20 || turns[0].ID != "run_01" || turns[19].ID != "run_20" || before != 1 {
		t.Fatalf("second page: %d turns, before %d, %v", len(turns), before, err)
	}
	if !slices.Equal(meta.ModelChanges, changes[:2]) {
		t.Fatalf("second page changes: %+v", meta.ModelChanges)
	}
	meta, turns, before, err = HistoryPage(ctx, home, sessionID, before)
	if err != nil || len(turns) != 1 || turns[0].ID != "run_21" || before != 0 {
		t.Fatalf("last page: %d turns, before %d, %v", len(turns), before, err)
	}
	if len(meta.ModelChanges) != 0 {
		t.Fatalf("last page changes: %+v", meta.ModelChanges)
	}
	if first, err := HistoryTurn(ctx, home, sessionID, "run_21"); err != nil || first.ID != "run_21" {
		t.Fatalf("read older turn directly: %+v, %v", first, err)
	}
	if _, err := HistoryTurn(ctx, home, "session_other", "run_21"); err == nil {
		t.Fatal("turn found through unrelated session")
	}
}
