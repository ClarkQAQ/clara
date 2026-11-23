package calendar

import (
	"context"
	"strings"

	"clara-cloud/ent"
	accountentity "clara-cloud/ent/account"
	"clara-cloud/ent/calendarentry"
	"clara-cloud/internal/db/entstore"
)

func (s *Service) Get(ctx context.Context, account, id string) (Entry, error) {
	if !validToken(id) {
		return Entry{}, invalid("calendar_entry_id_invalid", "Invalid calendar entry ID")
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	row, err := s.db.CalendarEntry.Query().Where(calendarentry.AccountIDEQ(account), calendarentry.IDEQ(id),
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
			Kind: Kind(row.Kind), Title: row.Title, Notes: row.Notes, Location: row.Location,
			StartDate: row.StartDate, EndDate: row.EndDate, DueDate: row.DueDate,
			StartAt: row.StartAt, EndAt: row.EndAt, DueAt: row.DueAt,
		},
	}
}

func normalizeEntry(data EntryData) (EntryData, error) {
	data.Title = strings.TrimSpace(data.Title)
	data.Location = strings.TrimSpace(data.Location)
	if data.Title == "" || !validLine(data.Title, 200) {
		return EntryData{}, invalid("calendar_title_invalid", "Enter a title of at most 200 characters")
	}
	if !validLine(data.Location, 400) || !validText(data.Notes, 16000) {
		return EntryData{}, invalid("calendar_entry_text_invalid", "Location or notes are too long or contain invalid characters")
	}
	var err error
	switch data.Kind {
	case KindEvent:
		err = validateEvent(data)
	case KindTask:
		err = validateTask(data)
	default:
		err = invalid("calendar_kind_invalid", "Select an event or a task")
	}
	return data, err
}

func validateEvent(data EntryData) error {
	if data.DueDate != "" || data.DueAt != nil {
		return invalid("calendar_event_time_required", "Events require a start and end")
	}
	if data.StartDate != "" || data.EndDate != "" {
		start, startErr := parseDate(data.StartDate)
		end, endErr := parseDate(data.EndDate)
		if startErr != nil || endErr != nil || !end.After(start) || data.StartAt != nil || data.EndAt != nil {
			return invalid("calendar_all_day_range_invalid", "Enter a valid all-day date range")
		}
		return nil
	}
	if data.StartAt == nil || data.EndAt == nil || !validInstant(*data.StartAt) || !validInstant(*data.EndAt) || *data.EndAt <= *data.StartAt {
		return invalid("calendar_event_range_invalid", "Enter a valid start and end time with the end after the start")
	}
	return nil
}

func validateTask(data EntryData) error {
	if data.StartDate != "" || data.EndDate != "" || data.StartAt != nil || data.EndAt != nil || data.Location != "" {
		return invalid("calendar_task_time_invalid", "Tasks use a due date or time")
	}
	if data.DueAt != nil && (data.DueDate != "" || !validInstant(*data.DueAt)) {
		return invalid("calendar_due_invalid", "Enter a valid due date or time")
	}
	if data.DueDate != "" {
		_, err := parseDate(data.DueDate)
		return err
	}
	return nil
}

func applyEntryData(change *ent.CalendarEntryMutation, data EntryData) {
	change.SetTitle(data.Title)
	change.SetNotes(data.Notes)
	change.SetLocation(data.Location)
	change.SetSearchText(strings.ToLower(strings.Join([]string{data.Title, data.Notes, data.Location}, "\n")))
	change.SetStartDate(data.StartDate)
	change.SetEndDate(data.EndDate)
	change.SetDueDate(data.DueDate)
	if data.StartAt == nil {
		change.ClearStartAt()
	} else {
		change.SetStartAt(*data.StartAt)
	}
	if data.EndAt == nil {
		change.ClearEndAt()
	} else {
		change.SetEndAt(*data.EndAt)
	}
	if data.DueAt == nil {
		change.ClearDueAt()
	} else {
		change.SetDueAt(*data.DueAt)
	}
}
