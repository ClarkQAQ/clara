package calendar

import (
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"clara/internal/db/ent/calendarentry"
	"clara/internal/db/ent/calendaroperation"
)

func exerciseLegacyLocationReceipts(t *testing.T, svc *Service) {
	ctx := t.Context()
	const account, id = "location-receipts", "retired-legacy-event"
	addAccount(t, svc, account)
	const createHash = "cfb4228bd2a3fa4476904d1c600329b8ffffc84479829e80fec108b5c8d5f277"
	const createHashWithoutLocation = "377b10361bd2fa65f979688a0c7c8a4e6044119c9699c6dd1e22b8ce06fea2eb"
	const updateHash = "31009bc58be5cfb05fa45fc3d2628f08a86a2b5de432da8392cbcf3b0a886948"
	data := EntryData{Kind: KindEvent, Title: "  Legacy event  ", Notes: "Old notes", Location: "  Legacy venue\t", StartDate: "2026-03-08", EndDate: "2026-03-09"}
	if err := svc.db.CalendarEntry.Create().SetID(id).SetAccountID(account).SetKind(calendarentry.KindEvent).
		SetTitle("Legacy newer event").SetNotes(data.Notes).SetLocation("Latest venue").
		SetStartDate(data.StartDate).SetEndDate(data.EndDate).SetVersion(2).SetCreatedAt(1).SetUpdatedAt(2).
		SetSearchText("legacy newer event\nold notes\nlatest venue").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []struct {
		operation, hash string
		version         int64
	}{
		{"legacy-create", createHash, 1},
		{"legacy-update", updateHash, 2},
	} {
		digest, err := hex.DecodeString(legacy.hash)
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.db.CalendarOperation.Create().SetAccountID(account).SetOperationID(legacy.operation).
			SetEntryID(id).SetEntryVersion(legacy.version).SetRequestHash(digest).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if replay, err := svc.Create(ctx, account, "legacy-create", data); err != nil || replay != (Mutation{ID: id, Version: 1}) {
		t.Fatalf("replay of pre-upgrade create = %+v, %v", replay, err)
	}
	wrong := data
	wrong.Location = "Another venue"
	if _, err := svc.Create(ctx, account, "legacy-create", wrong); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed location for pre-upgrade operation = %v", err)
	}
	updated := data
	updated.Title, updated.Location = "Legacy newer event", "  Latest venue  "
	if replay, err := svc.Update(ctx, account, "legacy-update", id, 1, updated); err != nil || replay != (Mutation{ID: id, Version: 2}) {
		t.Fatalf("replay of pre-upgrade update = %+v, %v", replay, err)
	}
	updated.Title, updated.Notes, updated.Location = "Edited after upgrade", "Briefing notes", "\x00"+strings.Repeat("界", 401)
	if changed, err := svc.Update(ctx, account, "new-update", id, 2, updated); err != nil || changed.Version != 3 {
		t.Fatalf("update with retired field = %+v, %v", changed, err)
	}
	row, err := svc.db.CalendarEntry.Get(ctx, id)
	if err != nil || row.Location != "Latest venue" || row.SearchText != "edited after upgrade\nbriefing notes" {
		t.Fatalf("stored event after update = %+v, %v", row, err)
	}
	entry, err := svc.Get(ctx, account, id)
	if err != nil || entry.Data.Location != "" || entry.Data.Notes != "Briefing notes" {
		t.Fatalf("public event after update = %+v, %v", entry, err)
	}

	created := create(t, svc, account, "new-create", data)
	data.Location = "Changed and ignored"
	if replay := create(t, svc, account, "new-create", data); replay != created {
		t.Fatalf("replay of new create = %+v, want %+v", replay, created)
	}
	row, err = svc.db.CalendarEntry.Get(ctx, created.ID)
	if err != nil || row.Location != "" || strings.Contains(row.SearchText, "venue") {
		t.Fatalf("new event persisted retired field = %+v, %v", row, err)
	}
	receipt, err := svc.db.CalendarOperation.Query().Where(calendaroperation.AccountIDEQ(account), calendaroperation.OperationIDEQ("new-create")).Only(ctx)
	if err != nil || hex.EncodeToString(receipt.RequestHash) != createHashWithoutLocation {
		t.Fatalf("new receipt is not canonical = %+v, %v", receipt, err)
	}
	create(t, svc, account, "reminder-create", EntryData{Kind: KindTask, Title: "Reminder", Location: "\x00Ignored"})
}
