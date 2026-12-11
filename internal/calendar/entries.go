package calendar

import (
	"context"
	"strings"

	"clara/internal/db/ent"
	accountentity "clara/internal/db/ent/account"
	"clara/internal/db/ent/calendarentry"
	"clara/internal/db/entstore"
)

func (s *Service) Get(ctx context.Context, account, id string) (Entry, error) {
	if !validToken(id) {
		return Entry{}, invalid("calendar_entry_id_invalid", "Invalid calendar entry ID")
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	row, err := s.db.CalendarEntry.Query().Where(calendarentry.AccountIDEQ(account), calendarentry.IDEQ(id), calendarentry.KindEQ(calendarentry.KindTask),
		calendarentry.HasAccountWith(accountentity.DisabledEQ(false))).Only(ctx)
	if ent.IsNotFound(err) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, err
	}
	return calendarEntry(row), nil
}

func calendarEntry(row *ent.CalendarEntry) Entry {
	return Entry{
		ID: row.ID, Version: row.Version, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, CompletedAt: row.CompletedAt,
		Data: EntryData{
			Kind: Kind(row.Kind), Title: row.Title, Notes: row.Notes, DueDate: row.DueDate, DueAt: row.DueAt,
		},
	}
}

func normalizeEntry(data EntryData) (EntryData, error) {
	data.Title = strings.TrimSpace(data.Title)
	if data.Title == "" || !validLine(data.Title, 200) {
		return EntryData{}, invalid("calendar_title_invalid", "Enter a title of at most 200 characters")
	}
	if !validText(data.Notes, 16000) {
		return EntryData{}, invalid("calendar_entry_text_invalid", "Notes are too long or contain invalid characters")
	}
	if data.Kind == "" {
		data.Kind = KindTask
	}
	if data.Kind != KindTask {
		return EntryData{}, invalid("calendar_kind_invalid", "Select a reminder")
	}
	if data.DueAt != nil && (data.DueDate != "" || !validInstant(*data.DueAt)) {
		return EntryData{}, invalid("calendar_due_invalid", "Enter a valid due date or time")
	}
	if data.DueDate != "" {
		_, err := parseDate(data.DueDate)
		return data, err
	}
	return data, nil
}

func applyEntryData(change *ent.CalendarEntryMutation, data EntryData) {
	change.SetTitle(data.Title)
	change.SetNotes(data.Notes)
	change.SetSearchText(entrySearchText(data.Title, data.Notes))
	change.SetDueDate(data.DueDate)
	if data.DueAt == nil {
		change.ClearDueAt()
	} else {
		change.SetDueAt(*data.DueAt)
	}
}

func entrySearchText(title, notes string) string {
	return strings.ToLower(title + "\n" + notes)
}
