package session

import (
	"strconv"
	"testing"

	"clara/pkg/appwire"
)

func TestTaskHistoryCursorsAndForks(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	db, err := openDatabase(ctx, home, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, id := range []string{"a", "b", "fork"} {
		db.Session.Create().SetID("session_" + id).SetProject("/project").SetCwd("/project").SetUpdatedKey("").SetMetadata([]byte("{}")).SetCheckpoint([]byte("{}")).ExecX(ctx)
		turn := id
		if id == "fork" {
			turn = "a"
		} else {
			db.Turn.Create().SetID(id).SetBeforeMessages([]byte("[]")).SetTranscript([]byte("{}")).ExecX(ctx)
			for i := range appwire.TaskPageSize + 2 {
				db.TaskRecord.Create().SetTaskID("client").SetTurnID(id).SetBody(id + strconv.Itoa(i)).ExecX(ctx)
			}
		}
		db.SessionTurn.Create().SetSessionID("session_" + id).SetTurnID(turn).SetPosition(0).ExecX(ctx)
	}
	req := appwire.Request{SessionID: "session_fork", TaskID: "client"}
	latest, err := TaskHistoryPage(ctx, home, req)
	if err != nil || !latest.More || len(latest.Events) != appwire.TaskPageSize || latest.Events[0].Text != "a2" {
		t.Fatalf("latest %+v %v", latest, err)
	}
	req.TaskBefore = latest.Events[0].Sequence
	first, err := TaskHistoryPage(ctx, home, req)
	if err != nil || first.More || len(first.Events) != 2 || first.Events[0].Text != "a0" {
		t.Fatalf("first %+v %v", first, err)
	}
	req.TaskBefore = 0
	req.TaskAfter = first.Events[0].Sequence
	forward, err := TaskHistoryPage(ctx, home, req)
	if err != nil || !forward.More || len(forward.Events) != appwire.TaskPageSize || forward.Events[0].Text != "a1" {
		t.Fatalf("forward %+v %v", forward, err)
	}
	req.TaskBefore = req.TaskAfter
	if _, err := TaskHistoryPage(ctx, home, req); err == nil {
		t.Fatal("ambiguous direction")
	}
}
