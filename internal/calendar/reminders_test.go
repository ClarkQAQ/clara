package calendar

import (
	"errors"
	"testing"
	"time"
)

func exerciseTaskScopes(t *testing.T, svc *Service) {
	ctx := t.Context()
	const owner, other = "list-tasks-owner", "list-tasks-other"
	addAccount(t, svc, owner)
	addAccount(t, svc, other)
	fixtures := []EntryData{
		{Kind: KindTask, Title: "due-clock", DueAt: at(t, "2026-03-08T01:00:00Z")},
		{Kind: KindTask, Title: "due-earlier", DueDate: "2026-03-06"},
		{Kind: KindTask, Title: "due-today", DueDate: "2026-03-08"},
		{Kind: KindTask, Title: "due-yesterday", DueDate: "2026-03-07"},
		{Kind: KindTask, Title: "later-clock", DueAt: at(t, "2026-03-08T01:00:00.001Z")},
		{Kind: KindTask, Title: "no-date"},
		{Kind: KindTask, Title: "no-date-finished"},
		{Kind: KindTask, Title: "overdue-finished", DueDate: "2026-03-06"},
		{Kind: KindTask, Title: "past-clock", DueAt: at(t, "2026-03-08T00:59:59.999Z")},
		{Kind: KindEvent, Title: "due-event", StartDate: "2026-03-07", EndDate: "2026-03-09"},
	}
	byTitle := make(map[string]Mutation, len(fixtures))
	for _, data := range fixtures {
		byTitle[data.Title] = create(t, svc, owner, data.Title, data)
	}
	for _, title := range []string{"overdue-finished", "no-date-finished"} {
		entry := byTitle[title]
		if _, err := svc.SetCompleted(ctx, owner, "finish-"+title, entry.ID, entry.Version, true); err != nil {
			t.Fatal(err)
		}
	}
	create(t, svc, other, "foreign", EntryData{Kind: KindTask, Title: "foreign", DueDate: "2026-03-06"})

	assertTitles(t, svc, owner, ListQuery{Scope: ScopeTasks}, "due-clock", "due-earlier", "due-today", "due-yesterday",
		"later-clock", "no-date", "no-date-finished", "overdue-finished", "past-clock")
	assertTitles(t, svc, owner, ListQuery{Scope: ScopeTasks, TaskState: TaskOpen},
		"due-clock", "due-earlier", "due-today", "due-yesterday", "later-clock", "no-date", "past-clock")
	assertTitles(t, svc, owner, ListQuery{Scope: ScopeTasks, TaskState: TaskCompleted}, "no-date-finished", "overdue-finished")
	assertTitles(t, svc, owner, ListQuery{Scope: ScopeTasks, FromDate: "2026-03-08", UntilDate: "2026-03-09"},
		"due-clock", "due-today", "later-clock", "past-clock")
	assertTitles(t, svc, owner, ListQuery{Scope: ScopeSearch, Query: "due", TaskState: TaskCompleted}, "due-event", "overdue-finished")
	assertTitles(t, svc, owner, ListQuery{Scope: ScopeSearch, Query: "due", TaskState: TaskOverdue}, "due-earlier", "due-yesterday")
	assertTitles(t, svc, owner, ListQuery{Scope: ScopeTasks, Query: "no-date", TaskState: TaskOpen}, "no-date")

	overdue := ListQuery{Scope: ScopeTasks, TaskState: TaskOverdue}
	assertTitles(t, svc, owner, overdue, "due-earlier", "due-yesterday", "past-clock")
	entry := byTitle["past-clock"]
	done, err := svc.SetCompleted(ctx, owner, "finish-past-clock", entry.ID, entry.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	assertTitles(t, svc, owner, overdue, "due-earlier", "due-yesterday")
	if _, err := svc.SetCompleted(ctx, owner, "reopen-past-clock", entry.ID, done.Version, false); err != nil {
		t.Fatal(err)
	}
	assertTitles(t, svc, owner, overdue, "due-earlier", "due-yesterday", "past-clock")

	if _, err := svc.UpdateSettings(ctx, owner, 0, "America/Los_Angeles", false); err != nil {
		t.Fatal(err)
	}
	assertTitles(t, svc, owner, overdue, "due-earlier", "past-clock")
}

func exerciseOverduePagination(t *testing.T, svc *Service) {
	ctx := t.Context()
	const owner, other = "overdue-page-owner", "overdue-page-other"
	addAccount(t, svc, owner)
	addAccount(t, svc, other)
	clock := svc.now
	t.Cleanup(func() { svc.now = clock })
	beforeMidnight := time.Date(2026, 3, 8, 15, 59, 59, 999_000_000, time.UTC)
	now := beforeMidnight.Add(-time.Hour)
	svc.now = func() time.Time { return now }
	for _, data := range []EntryData{
		{Kind: KindTask, Title: "new-clock", DueAt: at(t, "2026-03-08T15:59:59.999Z")},
		{Kind: KindTask, Title: "new-day", DueDate: "2026-03-08"},
		{Kind: KindTask, Title: "old-second", DueDate: "2026-03-07"},
		{Kind: KindTask, Title: "old-first", DueDate: "2026-03-07"},
	} {
		create(t, svc, owner, data.Title, data)
		now = now.Add(time.Minute)
	}
	now = beforeMidnight
	query := ListQuery{Scope: ScopeTasks, TaskState: TaskOverdue, Limit: 1}
	first, err := svc.List(ctx, owner, query)
	if err != nil || len(first.Entries) != 1 || first.Entries[0].Data.Title != "old-first" || first.NextCursor == "" {
		t.Fatalf("first overdue page = %+v, %v", first, err)
	}
	query.Cursor = first.NextCursor
	now = beforeMidnight.Add(2 * time.Millisecond)
	second, err := svc.List(ctx, owner, query)
	if err != nil || len(second.Entries) != 1 || second.Entries[0].Data.Title != "old-second" || second.NextCursor != "" {
		t.Fatalf("overdue page after midnight = %+v, %v", second, err)
	}
	assertTitles(t, svc, owner, ListQuery{Scope: ScopeTasks, TaskState: TaskOverdue}, "new-clock", "new-day", "old-first", "old-second")
	if _, err := svc.List(ctx, other, query); !errors.Is(err, ErrInvalid) {
		t.Fatalf("overdue cursor for different account = %v", err)
	}
	changedFilter := query
	changedFilter.TaskState = TaskOpen
	if _, err := svc.List(ctx, owner, changedFilter); !errors.Is(err, ErrInvalid) {
		t.Fatalf("overdue cursor with changed task state = %v", err)
	}
	decoded, err := decodeListCursor(first.NextCursor)
	if err != nil || decoded.AsOf == nil || *decoded.AsOf != beforeMidnight.UnixMilli() {
		t.Fatalf("overdue cursor = %+v, %v", decoded, err)
	}
	*decoded.AsOf = now.UnixMilli()
	query.Cursor, err = encodeListCursor(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.List(ctx, owner, query); !errors.Is(err, ErrInvalid) {
		t.Fatalf("overdue cursor with stale hash = %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, owner, 0, "UTC", false); err != nil {
		t.Fatal(err)
	}
	query.Cursor = first.NextCursor
	if _, err := svc.List(ctx, owner, query); !errors.Is(err, ErrInvalid) {
		t.Fatalf("overdue cursor after time zone change = %v", err)
	}
}

func TestLegacyCalendarListCursor(t *testing.T) {
	// The three-field cursor issued before reminder filters were added.
	const legacy = "eyJpZCI6InByZXZpb3VzLXBhZ2UiLCJjcmVhdGVkX2F0IjoxNzYwMDAwMDAwMDAwLCJxdWVyeV9oYXNoIjoiZENXVk5SUUhjWDU4U3dTZXBqQ0NJQ3E5d1Zjd29uRFBoUU9SaXdrS1U3YyJ9"
	query := ListQuery{Scope: ScopeSearch, Query: "fixture", Limit: 100, Cursor: legacy}
	position, err := prepareListCursor("legacy", "Asia/Shanghai", query, time.Now())
	if err != nil || position.ID != "previous-page" || position.CreatedAt != 1_760_000_000_000 || position.AsOf != nil {
		t.Fatalf("legacy calendar cursor = %+v, %v", position, err)
	}
	if encoded, err := encodeListCursor(position); err != nil || encoded != legacy {
		t.Fatalf("re-encoded legacy calendar cursor = %q, %v", encoded, err)
	}
}
