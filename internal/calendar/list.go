package calendar

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/calendarentry"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/entstore"
	entsql "entgo.io/ent/dialect/sql"
)

type listCursor struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"created_at"`
	QueryHash string `json:"query_hash"`
	AsOf      *int64 `json:"as_of,omitempty"`
}

func (s *Service) List(ctx context.Context, account string, input ListQuery) (Page, error) {
	query, from, until, err := normalizeQuery(input)
	if err != nil {
		return Page{}, err
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	var page Page
	err = s.db.Read(ctx, func(tx *ent.Tx) error {
		if err := checkAccount(ctx, tx.Client(), account); err != nil {
			return err
		}
		now := s.now()
		settings, location, err := readSettings(ctx, tx.Client(), account, now)
		if err != nil {
			return err
		}
		cursor, err := prepareListCursor(account, settings.Timezone, query, now)
		if err != nil {
			return err
		}
		page.Settings = settings
		entries := filterEntries(tx.CalendarEntry.Query().Where(calendarentry.AccountIDEQ(account)), query)
		if query.FromDate != "" {
			entries.Where(dateRange(query.FromDate, query.UntilDate, from, until, location))
		}
		if cursor.AsOf != nil {
			entries.Where(overdueBefore(*cursor.AsOf, location))
		}
		if query.Cursor != "" {
			entries.Where(calendarentry.Or(calendarentry.CreatedAtLT(cursor.CreatedAt),
				calendarentry.And(calendarentry.CreatedAtEQ(cursor.CreatedAt), calendarentry.IDLT(cursor.ID))))
		}
		rows, err := entries.Order(calendarentry.ByCreatedAt(entsql.OrderDesc()), calendarentry.ByID(entsql.OrderDesc())).Limit(query.Limit + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > query.Limit {
			rows = rows[:query.Limit]
			last := rows[len(rows)-1]
			cursor.ID, cursor.CreatedAt = last.ID, last.CreatedAt
			page.NextCursor, err = encodeListCursor(cursor)
			if err != nil {
				return err
			}
		}
		page.Entries = make([]Entry, 0, len(rows))
		for _, row := range rows {
			page.Entries = append(page.Entries, calendarEntry(row))
		}
		return nil
	})
	if err != nil {
		return Page{}, err
	}
	return page, nil
}

func normalizeQuery(query ListQuery) (ListQuery, time.Time, time.Time, error) {
	if query.Scope == "" {
		query.Scope = ScopeRange
	}
	query.Query = strings.ToLower(strings.TrimSpace(query.Query))
	if query.Limit == 0 {
		query.Limit = 100
	}
	if query.Limit < 1 || query.Limit > 200 || !validLine(query.Query, 200) || len(query.Cursor) > 512 {
		return ListQuery{}, time.Time{}, time.Time{}, invalid("calendar_query_invalid", "Invalid calendar query")
	}
	switch query.Scope {
	case ScopeRange, ScopeUnscheduled, ScopeCompleted, ScopeTasks:
	case ScopeSearch:
		if query.Query == "" {
			return ListQuery{}, time.Time{}, time.Time{}, invalid("calendar_search_required", "Enter a search term")
		}
	default:
		return ListQuery{}, time.Time{}, time.Time{}, invalid("calendar_query_range_invalid", "Specify a valid calendar query range")
	}
	if query.Kind != "" && query.Kind != KindEvent && query.Kind != KindTask ||
		query.TaskState != "" && query.TaskState != TaskOpen && query.TaskState != TaskCompleted && query.TaskState != TaskOverdue {
		return ListQuery{}, time.Time{}, time.Time{}, invalid("calendar_filter_invalid", "Invalid calendar entry type or task status")
	}
	if query.Scope == ScopeRange || query.FromDate != "" || query.UntilDate != "" {
		from, fromErr := parseDate(query.FromDate)
		until, untilErr := parseDate(query.UntilDate)
		if fromErr != nil || untilErr != nil || !until.After(from) || until.After(from.AddDate(0, 0, 380)) {
			return ListQuery{}, time.Time{}, time.Time{}, invalid("calendar_query_range_too_large", "Select a valid date range of up to 380 days")
		}
		return query, from, until, nil
	}
	return query, time.Time{}, time.Time{}, nil
}

func filterEntries(entries *ent.CalendarEntryQuery, query ListQuery) *ent.CalendarEntryQuery {
	if query.Kind != "" {
		entries.Where(calendarentry.KindEQ(calendarentry.Kind(query.Kind)))
	}
	switch query.Scope {
	case ScopeUnscheduled:
		entries.Where(calendarentry.KindEQ(calendarentry.KindTask), calendarentry.DueDateEQ(""), calendarentry.DueAtIsNil())
	case ScopeCompleted:
		entries.Where(calendarentry.KindEQ(calendarentry.KindTask), calendarentry.CompletedAtNotNil())
	case ScopeTasks:
		entries.Where(calendarentry.KindEQ(calendarentry.KindTask))
	}
	switch query.TaskState {
	case TaskOpen:
		entries.Where(calendarentry.CompletedAtIsNil())
	case TaskCompleted:
		entries.Where(calendarentry.Or(calendarentry.KindEQ(calendarentry.KindEvent), calendarentry.CompletedAtNotNil()))
	}
	if query.Query != "" {
		entries.Where(calendarentry.SearchTextContains(query.Query))
	}
	return entries
}

func overdueBefore(cutoff int64, location *time.Location) predicate.CalendarEntry {
	today := time.UnixMilli(cutoff).In(location).Format(time.DateOnly)
	return calendarentry.And(calendarentry.KindEQ(calendarentry.KindTask), calendarentry.CompletedAtIsNil(),
		calendarentry.Or(calendarentry.DueAtLT(cutoff),
			calendarentry.And(calendarentry.DueDateNEQ(""), calendarentry.DueDateLT(today))))
}

func dateRange(fromDate, untilDate string, from, until time.Time, location *time.Location) predicate.CalendarEntry {
	parts := []predicate.CalendarEntry{
		calendarentry.And(calendarentry.StartDateLT(untilDate), calendarentry.EndDateGT(fromDate)),
		calendarentry.And(calendarentry.DueDateGTE(fromDate), calendarentry.DueDateLT(untilDate)),
	}
	for _, span := range dateWindows(from, until, location) {
		fromAt, untilAt := span.from.UnixMilli(), span.until.UnixMilli()
		parts = append(parts,
			calendarentry.And(calendarentry.StartAtLT(untilAt), calendarentry.EndAtGT(fromAt)),
			calendarentry.And(calendarentry.DueAtGTE(fromAt), calendarentry.DueAtLT(untilAt)),
		)
	}
	return calendarentry.Or(parts...)
}

func prepareListCursor(account, timezone string, query ListQuery, now time.Time) (listCursor, error) {
	var cursor listCursor
	if query.Cursor != "" {
		var err error
		cursor, err = decodeListCursor(query.Cursor)
		if err != nil {
			return listCursor{}, err
		}
	} else if query.TaskState == TaskOverdue {
		at := now.UnixMilli()
		cursor.AsOf = &at
	}
	if (cursor.AsOf != nil) != (query.TaskState == TaskOverdue) {
		return listCursor{}, expiredListCursor()
	}
	signature, err := listSignature(account, timezone, query, cursor.AsOf)
	if err != nil {
		return listCursor{}, err
	}
	if query.Cursor != "" && cursor.QueryHash != signature {
		return listCursor{}, expiredListCursor()
	}
	cursor.QueryHash = signature
	return cursor, nil
}

func listSignature(account, timezone string, query ListQuery, asOf *int64) (string, error) {
	query.Cursor = ""
	query.Limit = 0
	if query.FromDate == "" && asOf == nil {
		timezone = ""
	}
	data, err := json.Marshal(struct {
		Account  string
		Timezone string
		Query    ListQuery
		AsOf     *int64 `json:",omitempty"`
	}{account, timezone, query, asOf})
	if err != nil {
		return "", err
	}
	fingerprint := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(fingerprint[:]), nil
}

func encodeListCursor(cursor listCursor) (string, error) {
	data, err := json.Marshal(cursor)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func decodeListCursor(value string) (listCursor, error) {
	var cursor listCursor
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || json.Unmarshal(data, &cursor) != nil || !validToken(cursor.ID) || !validInstant(cursor.CreatedAt) ||
		cursor.AsOf != nil && !validInstant(*cursor.AsOf) {
		return listCursor{}, expiredListCursor()
	}
	return cursor, nil
}

func expiredListCursor() error {
	return invalid("calendar_cursor_expired", "Calendar cursor expired. Reload the results.")
}
