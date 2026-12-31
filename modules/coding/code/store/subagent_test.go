package code

import (
	"encoding/json"
	"testing"

	"clara/pkg/tool/subagent"
)

func TestSubagentReceiptSurvivesReopen(t *testing.T) {
	ctx, home := t.Context(), t.TempDir()
	db, err := openDatabase(ctx, home, true)
	if err != nil {
		t.Fatal(err)
	}
	store := New(home, Meta{})
	store.db = db
	for _, turn := range []string{"first", "second"} {
		db.Turn.Create().SetID(turn).SetBeforeMessages([]byte("[]")).SetTranscript([]byte("{}")).ExecX(ctx)
		store.data.Active = &Turn{ID: turn}
		for _, outcome := range []json.RawMessage{nil, json.RawMessage(`{"result":{"turn":"` + turn + `"}}`)} {
			event := subagent.Event{ID: "child", ScriptID: "code_1/c1", Kind: "subagent.receipt", Outcome: outcome}
			if err := store.RecordTask(ctx, event); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openDatabase(ctx, home, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store = New(home, Meta{})
	store.db = db
	store.data.Active = &Turn{ID: "first"}
	receipt, err := store.SubagentReceipt(ctx, "code_1/c1")
	if err != nil || receipt.ID != "child" || string(receipt.Outcome) != `{"result":{"turn":"first"}}` {
		t.Fatalf("receipt %+v %v", receipt, err)
	}
	if _, err := store.SubagentReceipt(ctx, "code_1/c2"); err == nil {
		t.Fatal("accepted an unrelated call")
	}
}
