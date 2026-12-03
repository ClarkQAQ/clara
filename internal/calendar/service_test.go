package calendar

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"clara/internal/db/ent/accountpreference"
	"clara/internal/db/ent/calendarentry"
	"clara/internal/db/ent/calendaroperation"
	"clara/internal/db/entstore"
	"clara/internal/testutil/postgresfixture"
)

func TestCalendarPersistence(t *testing.T) {
	for _, dialect := range []string{"SQLite", "PostgreSQL"} {
		t.Run(dialect, func(t *testing.T) {
			cfg := entstore.Config{DataRoot: t.TempDir()}
			if dialect == "PostgreSQL" {
				cfg.DatabaseURL = postgresfixture.DSN(t)
			}
			store, err := entstore.Initialize(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			svc := New(store)
			svc.now = func() time.Time { return time.Date(2026, 3, 8, 1, 0, 0, 0, time.UTC) }
			t.Run("persistence and isolation", func(t *testing.T) { exerciseMutations(t, svc) })
			t.Run("civil dates and DST", func(t *testing.T) { exerciseDateRanges(t, svc) })
			t.Run("search and pagination", func(t *testing.T) { exerciseSearch(t, svc) })
			t.Run("legacy location receipts", func(t *testing.T) { exerciseLegacyLocationReceipts(t, svc) })
			t.Run("legacy location search reindex", func(t *testing.T) { exerciseLocationSearchReindex(t, svc) })
			t.Run("committed change receipts", func(t *testing.T) { exerciseCommittedChanges(t, svc) })
			t.Run("task scopes and overdue deadlines", func(t *testing.T) { exerciseTaskScopes(t, svc) })
			t.Run("overdue pagination", func(t *testing.T) { exerciseOverduePagination(t, svc) })
			t.Run("concurrent mutations", func(t *testing.T) { exerciseConcurrentMutations(t, svc) })
		})
	}
}

func exerciseCommittedChanges(t *testing.T, svc *Service) {
	const owner = "receipt-owner"
	addAccount(t, svc, owner)
	check := func(operation string, wantChanged bool, wantErr error, call func(context.Context) (Mutation, error)) Mutation {
		t.Helper()
		ctx, changed := entstore.TrackCommittedChanges(t.Context())
		result, err := call(ctx)
		if !errors.Is(err, wantErr) || changed.Load() != wantChanged {
			t.Fatalf("%s: state changed = %v, want %v, result = %+v, error = %v, want %v", operation, changed.Load(), wantChanged, result, err, wantErr)
		}
		return result
	}
	data := EntryData{Kind: KindTask, Title: "Follow up", DueAt: at(t, "2026-03-08T01:00:00Z")}
	createTask := func(ctx context.Context) (Mutation, error) { return svc.Create(ctx, owner, "create", data) }
	created := check("create", true, nil, createTask)
	if replayed := check("replay", false, nil, createTask); replayed != created {
		t.Fatalf("create replay = %+v, want %+v", replayed, created)
	}
	noop := check("same entry data", false, nil, func(ctx context.Context) (Mutation, error) {
		sameTime := *data.DueAt
		return svc.Update(ctx, owner, "same", created.ID, created.Version, EntryData{Kind: KindTask, Title: "  Follow up  ", DueAt: &sameTime})
	})
	if noop.Version != created.Version+1 {
		t.Fatalf("same-value edit changed the public versioning behavior: %+v", noop)
	}
	check("stale revision", false, ErrConflict, func(ctx context.Context) (Mutation, error) {
		return svc.SetCompleted(ctx, owner, "stale", created.ID, created.Version, true)
	})
	completed := check("complete", true, nil, func(ctx context.Context) (Mutation, error) {
		return svc.SetCompleted(ctx, owner, "complete", created.ID, noop.Version, true)
	})
	if repeat := check("complete again", false, nil, func(ctx context.Context) (Mutation, error) {
		return svc.SetCompleted(ctx, owner, "repeat", created.ID, completed.Version, true)
	}); repeat != completed {
		t.Fatalf("repeated completion = %+v, want %+v", repeat, completed)
	}
	check("delete", true, nil, func(ctx context.Context) (Mutation, error) {
		return svc.Delete(ctx, owner, "delete", created.ID, completed.Version)
	})
}

func addAccount(t *testing.T, svc *Service, account string) {
	t.Helper()
	err := svc.db.Account.Create().SetID(account).SetEmail(account + "@example.test").SetPasswordHash("test").SetCreatedAt(1).Exec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
}

func create(t *testing.T, svc *Service, account, operation string, data EntryData) Mutation {
	t.Helper()
	result, err := svc.Create(t.Context(), account, operation, data)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func at(t *testing.T, text string) *int64 {
	t.Helper()
	instant, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatal(err)
	}
	ms := instant.UnixMilli()
	return &ms
}

func exerciseMutations(t *testing.T, svc *Service) {
	ctx := t.Context()
	const owner, other = "owner", "other"
	addAccount(t, svc, owner)
	addAccount(t, svc, other)

	defaultSettings, err := svc.GetSettings(ctx, owner)
	if err != nil || defaultSettings != (Settings{Timezone: "Asia/Shanghai", Today: "2026-03-08"}) {
		t.Fatalf("default settings = %+v, %v", defaultSettings, err)
	}
	err = svc.db.AccountPreference.Create().SetAccountID(owner).SetDeleteConversationFiles(true).Exec(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := svc.UpdateSettings(ctx, owner, 0, "America/New_York", true)
	if err != nil || settings != (Settings{Timezone: "America/New_York", Today: "2026-03-07", ShowLunar: true, Version: 1}) {
		t.Fatalf("saved settings = %+v, %v", settings, err)
	}
	if _, err := svc.UpdateSettings(ctx, owner, 0, "UTC", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale settings = %v", err)
	}
	if _, err := svc.UpdateSettings(ctx, owner, 1, "Local", false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid timezone = %v", err)
	}
	saved, err := svc.GetSettings(ctx, owner)
	if err != nil || saved != settings {
		t.Fatalf("re-read settings = %+v, %v", saved, err)
	}
	pref, err := svc.db.AccountPreference.Query().Where(accountpreference.AccountIDEQ(owner)).Only(ctx)
	if err != nil || !pref.DeleteConversationFiles {
		t.Fatalf("unrelated account preference = %+v, %v", pref, err)
	}

	data := EntryData{Kind: KindTask, Title: "  \u4e70\u5496\u5561  ", Notes: "\u9009\u6df1\u70d8\u7119\n\u4e70\u4e24\u5305", DueAt: at(t, "2026-03-08T01:00:00Z")}
	created := create(t, svc, owner, "create", data)
	if !strings.HasPrefix(created.ID, "calendar_entry_") || len(created.ID) != len("calendar_entry_")+26 {
		t.Fatalf("created calendar entry TypeID = %q", created.ID)
	}
	if created.Version != 1 || create(t, svc, owner, "create", data) != created {
		t.Fatalf("create replay = %+v", created)
	}
	if _, err := svc.Create(ctx, owner, "create", EntryData{Kind: KindTask, Title: "\u5176\u4ed6\u5185\u5bb9"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("reused operation with new input = %v", err)
	}
	if _, err := svc.Get(ctx, other, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign entry = %v", err)
	}
	if _, err := svc.Delete(ctx, other, "attempt", created.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign deletion = %v", err)
	}
	if _, err := svc.RecoverMutation(ctx, other, "create"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign receipt = %v", err)
	}
	otherEntry := create(t, svc, other, "create", data)
	if otherEntry.ID == created.ID {
		t.Fatal("second account re-used the first account's entry ID")
	}

	data.DueAt = nil
	data.DueDate = "2026-03-08"
	updated, err := svc.Update(ctx, owner, "update", created.ID, 1, data)
	if err != nil || updated.Version != 2 {
		t.Fatalf("update = %+v, %v", updated, err)
	}
	if replay, err := svc.Update(ctx, owner, "update", created.ID, 1, data); err != nil || replay != updated {
		t.Fatalf("replayed update = %+v, %v", replay, err)
	}
	entry, err := svc.Get(ctx, owner, created.ID)
	if err != nil || entry.Data.DueAt != nil || entry.Data.DueDate != data.DueDate || entry.Data.Title != "\u4e70\u5496\u5561" || entry.Data.Notes != data.Notes {
		t.Fatalf("updated entry = %+v, %v", entry, err)
	}
	if _, err := svc.SetCompleted(ctx, owner, "complete-stale", created.ID, 1, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale completion = %v", err)
	}
	complete, err := svc.SetCompleted(ctx, owner, "complete", created.ID, 2, true)
	if err != nil || complete.Version != 3 {
		t.Fatalf("completed = %+v, %v", complete, err)
	}
	completedPage, err := svc.List(ctx, owner, ListQuery{Scope: ScopeCompleted})
	if err != nil || len(completedPage.Entries) != 1 || completedPage.Entries[0].CompletedAt == nil {
		t.Fatalf("completed list = %+v, %v", completedPage, err)
	}
	if repeat, err := svc.SetCompleted(ctx, owner, "already-completed", created.ID, 3, true); err != nil || repeat != complete {
		t.Fatalf("no-op completion = %+v, %v", repeat, err)
	}
	reopen, err := svc.SetCompleted(ctx, owner, "reopen", created.ID, 3, false)
	if err != nil || reopen.Version != 4 {
		t.Fatalf("reopened = %+v, %v", reopen, err)
	}
	result, err := svc.Delete(ctx, owner, "delete", created.ID, 4)
	if err != nil || result.Version != 5 {
		t.Fatalf("deleted = %+v, %v", result, err)
	}
	if replay, err := svc.Delete(ctx, owner, "delete", created.ID, 4); err != nil || replay != result {
		t.Fatalf("replayed deletion = %+v, %v", replay, err)
	}
	if receipt, err := svc.RecoverMutation(ctx, owner, "delete"); err != nil || receipt != result {
		t.Fatalf("receipt for deleted row = %+v, %v", receipt, err)
	}
	if _, err := svc.Get(ctx, owner, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted entry = %v", err)
	}

	create(t, svc, owner, "account-cascade", EntryData{Kind: KindTask, Title: "\u8d2d\u4e70\u6c34\u679c"})
	if err := svc.db.Account.DeleteOneID(owner).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	entries, err := svc.db.CalendarEntry.Query().Where(calendarentry.AccountIDEQ(owner)).Count(ctx)
	if err != nil || entries != 0 {
		t.Fatalf("account cascade left %d entries, %v", entries, err)
	}
	receipts, err := svc.db.CalendarOperation.Query().Where(calendaroperation.AccountIDEQ(owner)).Count(ctx)
	if err != nil || receipts != 0 {
		t.Fatalf("account cascade left %d receipts, %v", receipts, err)
	}
}

func exerciseDateRanges(t *testing.T, svc *Service) {
	ctx := t.Context()
	const account = "date-ranges"
	addAccount(t, svc, account)
	if _, err := svc.UpdateSettings(ctx, account, 0, "America/New_York", false); err != nil {
		t.Fatal(err)
	}
	for _, data := range []EntryData{
		{Kind: KindEvent, Title: "midnight-end", StartAt: at(t, "2026-03-08T04:30:00Z"), EndAt: at(t, "2026-03-08T05:00:00Z")},
		{Kind: KindEvent, Title: "cross-midnight", StartAt: at(t, "2026-03-08T04:30:00Z"), EndAt: at(t, "2026-03-08T05:30:00Z")},
		{Kind: KindEvent, Title: "all-day", StartDate: "2026-03-08", EndDate: "2026-03-10"},
		{Kind: KindTask, Title: "date-due", DueDate: "2026-03-08"},
		{Kind: KindTask, Title: "spring-final-minute", DueAt: at(t, "2026-03-09T03:59:00Z")},
		{Kind: KindTask, Title: "next-day-start", DueAt: at(t, "2026-03-09T04:00:00Z")},
		{Kind: KindTask, Title: "fall-first-occurrence", DueAt: at(t, "2026-11-01T05:30:00Z")},
		{Kind: KindTask, Title: "fall-second-occurrence", DueAt: at(t, "2026-11-01T06:30:00Z")},
		{Kind: KindTask, Title: "unscheduled"},
	} {
		create(t, svc, account, data.Title, data)
	}
	assertTitles(t, svc, account, ListQuery{FromDate: "2026-03-08", UntilDate: "2026-03-09"}, "all-day", "cross-midnight", "date-due", "spring-final-minute")
	assertTitles(t, svc, account, ListQuery{FromDate: "2026-03-09", UntilDate: "2026-03-10"}, "all-day", "next-day-start")
	assertTitles(t, svc, account, ListQuery{FromDate: "2026-03-10", UntilDate: "2026-03-11"})
	assertTitles(t, svc, account, ListQuery{FromDate: "2026-11-01", UntilDate: "2026-11-02"}, "fall-first-occurrence", "fall-second-occurrence")
	assertTitles(t, svc, account, ListQuery{Scope: ScopeUnscheduled}, "unscheduled")
	if _, err := svc.UpdateSettings(ctx, account, 1, "Asia/Shanghai", true); err != nil {
		t.Fatal(err)
	}
	assertTitles(t, svc, account, ListQuery{FromDate: "2026-03-08", UntilDate: "2026-03-09"}, "all-day", "cross-midnight", "date-due", "midnight-end")
	for _, invalidData := range []EntryData{
		{Kind: KindEvent, Title: "mixed", StartAt: at(t, "2026-03-08T09:00:00Z"), StartDate: "2026-03-08", EndDate: "2026-03-09"},
		{Kind: KindEvent, Title: "empty span", StartDate: "2026-03-08", EndDate: "2026-03-08"},
		{Kind: KindTask, Title: "bad date", DueDate: "2026-02-29"},
		{Kind: KindTask, Title: "bad date width", DueDate: "2026-3-8"},
		{Kind: KindTask, Title: "contains nul", Notes: "\x00"},
	} {
		if _, err := svc.Create(ctx, account, "invalid", invalidData); !errors.Is(err, ErrInvalid) {
			t.Errorf("created invalid data %+v: %v", invalidData, err)
		}
	}
	valid := EntryData{Kind: KindTask, Title: "leap day", DueDate: "2028-02-29"}
	create(t, svc, account, "invalid", valid)
	assertTitles(t, svc, account, ListQuery{FromDate: "2028-02-29", UntilDate: "2028-03-01"}, "leap day")
}

func assertTitles(t *testing.T, svc *Service, account string, query ListQuery, want ...string) {
	t.Helper()
	page, err := svc.List(t.Context(), account, query)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range page.Entries {
		got = append(got, entry.Data.Title)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("query %+v returned %v, want %v", query, got, want)
	}
}

func exerciseSearch(t *testing.T, svc *Service) {
	const owner, other = "search-owner", "search-other"
	addAccount(t, svc, owner)
	addAccount(t, svc, other)
	for i, data := range []EntryData{
		{Kind: KindEvent, Title: "event", Notes: "CAFÉ", StartDate: "2026-03-08", EndDate: "2026-03-09"},
		{Kind: KindTask, Title: "open", Notes: "Café %_", DueDate: "2026-03-08"},
		{Kind: KindTask, Title: "CAF\u00c9 \u5b8c\u6210", DueDate: "2026-03-08"},
	} {
		created := create(t, svc, owner, "create-"+strconv.Itoa(i), data)
		if data.Title == "CAF\u00c9 \u5b8c\u6210" {
			if _, err := svc.SetCompleted(t.Context(), owner, "finish", created.ID, 1, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	create(t, svc, other, "foreign", EntryData{Kind: KindTask, Title: "foreign", Notes: "CAFÉ %_"})
	assertTitles(t, svc, owner, ListQuery{Scope: ScopeSearch, Query: "  CAFÉ  ", TaskState: TaskOpen}, "event", "open")
	assertTitles(t, svc, owner, ListQuery{Scope: ScopeSearch, Query: "%_"}, "open")
	assertTitles(t, svc, owner, ListQuery{Scope: ScopeCompleted}, "CAF\u00c9 \u5b8c\u6210")
	query := ListQuery{Scope: ScopeSearch, Query: "CAFÉ", Limit: 1}
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		page, err := svc.List(t.Context(), owner, query)
		if err != nil || len(page.Entries) != 1 || seen[page.Entries[0].ID] || (page.NextCursor == "") != (i == 2) {
			t.Fatalf("page %d = %+v, %v", i, page, err)
		}
		seen[page.Entries[0].ID] = true
		query.Cursor = page.NextCursor
		if i == 0 {
			if _, err := svc.List(t.Context(), other, query); !errors.Is(err, ErrInvalid) {
				t.Fatalf("foreign pagination cursor = %v", err)
			}
		}
	}
}

func exerciseConcurrentMutations(t *testing.T, svc *Service) {
	const account = "concurrent"
	addAccount(t, svc, account)
	n := 8
	created := make([]Mutation, n)
	failures := make([]error, n)
	var workers sync.WaitGroup
	for i := range n {
		workers.Go(func() {
			created[i], failures[i] = svc.Create(t.Context(), account, "shared-operation", EntryData{Kind: KindTask, Title: "\u91c7\u8d2d"})
		})
	}
	workers.Wait()
	for i, err := range failures {
		if err != nil || created[i] != created[0] || created[i].Version != 1 {
			t.Fatalf("concurrent creation %d = %+v, %v", i, created[i], err)
		}
	}
	assertTitles(t, svc, account, ListQuery{Scope: ScopeUnscheduled}, "\u91c7\u8d2d")
	run := func(name string) error {
		_, err := svc.Update(t.Context(), account, name, created[0].ID, 1, EntryData{Kind: KindTask, Title: name})
		return err
	}
	var left, right error
	workers.Go(func() { left = run("left") })
	workers.Go(func() { right = run("right") })
	workers.Wait()
	if !(left == nil && errors.Is(right, ErrConflict) || right == nil && errors.Is(left, ErrConflict)) {
		t.Fatalf("concurrent update = %v, %v", left, right)
	}
}

func TestDateWindows(t *testing.T) {
	for _, test := range []struct {
		date, zone string
		instants   [][2]string
	}{
		{"2018-11-04", "America/Sao_Paulo", [][2]string{{"2018-11-04T03:00:00Z", "2018-11-05T02:00:00Z"}}},
		{"2011-12-30", "Pacific/Apia", nil},
		{"2011-12-31", "Pacific/Apia", [][2]string{{"2011-12-30T10:00:00Z", "2011-12-31T10:00:00Z"}}},
		{"2026-03-08", "America/New_York", [][2]string{{"2026-03-08T05:00:00Z", "2026-03-09T04:00:00Z"}}},
		{"2026-11-01", "America/New_York", [][2]string{{"2026-11-01T04:00:00Z", "2026-11-02T05:00:00Z"}}},
		{"2040-12-31", "America/New_York", [][2]string{{"2040-12-31T05:00:00Z", "2041-01-01T05:00:00Z"}}},
		{"2009-10-31", "America/St_Johns", [][2]string{
			{"2009-10-31T02:30:00Z", "2009-11-01T02:30:00Z"}, {"2009-11-01T02:31:00Z", "2009-11-01T03:30:00Z"},
		}},
		{"2009-11-01", "America/St_Johns", [][2]string{
			{"2009-11-01T02:30:00Z", "2009-11-01T02:31:00Z"}, {"2009-11-01T03:30:00Z", "2009-11-02T03:30:00Z"},
		}},
	} {
		t.Run(test.date+" "+test.zone, func(t *testing.T) {
			civil, err := parseDate(test.date)
			if err != nil {
				t.Fatal(err)
			}
			location, err := loadTimezone(test.zone)
			if err != nil {
				t.Fatal(err)
			}
			got := dateWindows(civil, civil.AddDate(0, 0, 1), location)
			if len(got) != len(test.instants) {
				t.Fatalf("date windows = %v, want %v", got, test.instants)
			}
			for i, want := range test.instants {
				if got[i].from.UnixMilli() != *at(t, want[0]) || got[i].until.UnixMilli() != *at(t, want[1]) {
					t.Errorf("date window %d = %v, want %v", i, got[i], want)
				}
			}
		})
	}
}
