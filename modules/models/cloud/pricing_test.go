package relay

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"clara/internal/apperror"
	"clara/internal/config"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/audit/cloud"
	"clara/internal/testutil"
)

func TestWeeklyPriceAtRequestStart(t *testing.T) {
	schedule, err := normalizeWeeklyPriceSchedule(&WeeklyPriceSchedule{Rules: []WeeklyPriceRule{
		{
			Name: "  \u5de5\u4f5c\u65e5  ", Weekdays: []int32{5, 1, 3}, AllDay: true, Input: "3", CacheRead: "0.25", Output: "4",
			StartTime: "08:00", EndTime: "09:00", TimeRanges: []WeeklyPriceTimeRange{{StartTime: "12:00", EndTime: "13:00"}},
		},
		{Weekdays: []int32{2, 4, 6}, StartTime: "17:00", EndTime: "22:00", Input: "5", Output: "6"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if schedule.Timezone != "Asia/Shanghai" || !slices.Equal(schedule.Rules[0].Weekdays, []int32{1, 3, 5}) {
		t.Fatalf("normalized schedule: %+v", schedule)
	}
	if rule := schedule.Rules[0]; rule.StartTime != "" || rule.EndTime != "" || len(rule.TimeRanges) != 0 {
		t.Fatalf("all-day rule retained time ranges: %+v", rule)
	}
	base := Price{Name: "Default price", Currency: "CNY", Input: "1", CacheRead: "0.5", Output: "2"}
	fullDay := Price{Name: "\u5de5\u4f5c\u65e5", Currency: "CNY", Input: "3", CacheRead: "0.25", Output: "4"}
	evening := Price{Name: "Window 2", Currency: "CNY", Input: "5", Output: "6"}
	price := base
	price.Name = ""
	price.WeeklySchedule = schedule
	for _, tc := range []struct {
		at   string
		want Price
	}{
		{"2026-01-04T15:59:59Z", base},
		{"2026-01-04T16:00:00Z", fullDay},
		{"2026-01-06T08:59:59Z", base},
		{"2026-01-06T09:00:00Z", evening},
		{"2026-01-06T13:59:59Z", evening},
		{"2026-01-06T14:00:00Z", base},
		{"2026-01-07T10:00:00Z", fullDay},
		{"2026-01-08T10:00:00Z", evening},
		{"2026-01-09T10:00:00Z", fullDay},
		{"2026-01-10T10:00:00Z", evening},
		{"2026-01-11T10:00:00Z", base},
		{"2026-01-12T10:00:00Z", fullDay},
	} {
		at, err := time.Parse(time.RFC3339, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := price.effectiveAt(at); got != tc.want {
			t.Errorf("price at %s = %+v, want %+v", tc.at, got, tc.want)
		}
	}
}

func TestWeeklyPriceAcrossMidnight(t *testing.T) {
	schedule, err := normalizeWeeklyPriceSchedule(&WeeklyPriceSchedule{Timezone: "UTC", Rules: []WeeklyPriceRule{
		{
			Weekdays: []int32{5, 7}, Input: "2", Output: "2",
			TimeRanges: []WeeklyPriceTimeRange{{StartTime: "08:00", EndTime: "10:00"}, {StartTime: "23:00", EndTime: "01:00"}},
		},
		{Weekdays: []int32{1}, StartTime: "01:00", EndTime: "02:00", Input: "3", Output: "3"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	price := Price{Input: "1", Output: "1", WeeklySchedule: schedule}
	for _, tc := range []struct {
		at   string
		want string
	}{
		{"2026-01-02T08:00:00Z", "2"},
		{"2026-01-02T10:00:00Z", "1"},
		{"2026-01-03T08:00:00Z", "1"},
		{"2026-01-04T07:59:59Z", "1"},
		{"2026-01-04T08:00:00Z", "2"},
		{"2026-01-04T09:59:59Z", "2"},
		{"2026-01-04T10:00:00Z", "1"},
		{"2026-01-04T22:59:59Z", "1"},
		{"2026-01-04T23:00:00Z", "2"},
		{"2026-01-05T00:59:59Z", "2"},
		{"2026-01-05T01:00:00Z", "3"},
		{"2026-01-05T02:00:00Z", "1"},
		{"2026-01-05T23:30:00Z", "1"},
	} {
		at, err := time.Parse(time.RFC3339, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := price.effectiveAt(at).Input; got != tc.want {
			t.Errorf("price at %s = %s, want %s", tc.at, got, tc.want)
		}
	}
}

func TestWeeklyPriceWithDaylightSavingTime(t *testing.T) {
	schedule, err := normalizeWeeklyPriceSchedule(&WeeklyPriceSchedule{Timezone: "America/New_York", Rules: []WeeklyPriceRule{
		{Weekdays: []int32{7}, StartTime: "01:15", EndTime: "01:45", Input: "2", Output: "2"},
		{Weekdays: []int32{7}, StartTime: "02:00", EndTime: "03:00", Input: "3", Output: "3"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	price := Price{Input: "1", Output: "1", WeeklySchedule: schedule}
	for _, tc := range []struct {
		at   string
		want string
	}{
		{"2026-03-08T06:59:59Z", "1"},
		{"2026-03-08T07:00:00Z", "1"},
		{"2026-11-01T05:30:00Z", "2"},
		{"2026-11-01T06:30:00Z", "2"},
	} {
		at, err := time.Parse(time.RFC3339, tc.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := price.effectiveAt(at).Input; got != tc.want {
			t.Errorf("price at %s = %s, want %s", tc.at, got, tc.want)
		}
	}
}

func TestRejectInvalidWeeklyPriceSchedules(t *testing.T) {
	for _, tc := range []struct {
		name  string
		zone  string
		rules []WeeklyPriceRule
		want  string
	}{
		{name: "unknown timezone", zone: "Asia/Missing", rules: []WeeklyPriceRule{{Weekdays: []int32{1}, AllDay: true, Input: "1", Output: "2"}}, want: "model_pricing_timezone_invalid"},
		{name: "host timezone", zone: "Local", rules: []WeeklyPriceRule{{Weekdays: []int32{1}, AllDay: true, Input: "1", Output: "2"}}, want: "model_pricing_timezone_invalid"},
		{name: "missing weekday", rules: []WeeklyPriceRule{{AllDay: true, Input: "1", Output: "2"}}, want: "model_pricing_days_required"},
		{name: "invalid weekday", rules: []WeeklyPriceRule{{Weekdays: []int32{0}, AllDay: true, Input: "1", Output: "2"}}, want: "model_pricing_weekday_invalid"},
		{name: "duplicate weekday", rules: []WeeklyPriceRule{{Weekdays: []int32{1, 1}, AllDay: true, Input: "1", Output: "2"}}, want: "model_pricing_weekday_invalid"},
		{name: "invalid price", rules: []WeeklyPriceRule{{Weekdays: []int32{1}, AllDay: true, Input: "1", CacheRead: "-1", Output: "2"}}, want: "model_pricing_rule_price_invalid"},
		{name: "unrecognized time", rules: []WeeklyPriceRule{{Weekdays: []int32{1}, StartTime: "7:00", EndTime: "08:00", Input: "1", Output: "2"}}, want: "model_pricing_times_invalid"},
		{name: "equal times", rules: []WeeklyPriceRule{{Weekdays: []int32{1}, StartTime: "07:00", EndTime: "07:00", Input: "1", Output: "2"}}, want: "model_pricing_times_invalid"},
		{name: "missing times", rules: []WeeklyPriceRule{{Weekdays: []int32{1}, Input: "1", Output: "2"}}, want: "model_pricing_times_invalid"},
		{name: "incomplete second range", rules: []WeeklyPriceRule{{
			Weekdays: []int32{1}, Input: "1", Output: "2",
			TimeRanges: []WeeklyPriceTimeRange{{StartTime: "07:00", EndTime: "08:00"}, {StartTime: "09:00"}},
		}}, want: "model_pricing_times_invalid"},
		{name: "ranges within one rule overlap", rules: []WeeklyPriceRule{{
			Weekdays: []int32{1}, Input: "1", Output: "2",
			TimeRanges: []WeeklyPriceTimeRange{{StartTime: "07:00", EndTime: "10:00"}, {StartTime: "09:00", EndTime: "11:00"}},
		}}, want: "model_pricing_overlap"},
		{name: "overnight overlap", rules: []WeeklyPriceRule{
			{
				Weekdays: []int32{7}, Input: "1", Output: "2",
				TimeRanges: []WeeklyPriceTimeRange{{StartTime: "08:00", EndTime: "10:00"}, {StartTime: "23:00", EndTime: "01:00"}},
			},
			{Weekdays: []int32{1}, AllDay: true, Input: "1", Output: "2"},
		}, want: "model_pricing_overlap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := normalizeWeeklyPriceSchedule(&WeeklyPriceSchedule{Timezone: tc.zone, Rules: tc.rules})
			detail, _ := apperror.Details(err)
			if !errors.Is(err, ErrPrice) || detail.Reason != tc.want {
				t.Fatalf("schedule error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestWeeklyPriceConfigVersions(t *testing.T) {
	ctx := t.Context()
	database, err := testutil.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	service, err := New(database, auth.Service{DB: database}, config.Env{BillingCurrency: "CNY"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	save := func(value Model) Model {
		t.Helper()
		saved, err := service.PutModel(ctx, audit.Actor{}, value)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	base := Price{Input: "1", CacheRead: "0.5", Output: "2"}
	fixed := save(Model{ID: "weekly", Price: &base})
	value := fixed
	value.Price = &Price{Input: base.Input, CacheRead: base.CacheRead, Output: base.Output, WeeklySchedule: &WeeklyPriceSchedule{Rules: []WeeklyPriceRule{
		{Weekdays: []int32{3, 1}, StartTime: "08:00", EndTime: "10:00", Input: "3", CacheRead: "0.25", Output: "4"},
	}}}
	weekly := save(value)
	if fixed.PriceVersion == 0 || weekly.PriceVersion <= fixed.PriceVersion {
		t.Fatalf("price versions: fixed %d, weekly %d", fixed.PriceVersion, weekly.PriceVersion)
	}
	version, err := database.ModelPrice.Get(ctx, weekly.PriceVersion)
	if err != nil {
		t.Fatal(err)
	}
	var fromVersion Price
	if err := json.Unmarshal([]byte(version.Price), &fromVersion); err != nil || !equalJSON(&fromVersion, weekly.Price) {
		t.Fatalf("stored version: %s, %v", version.Price, err)
	}
	fromDB, err := modelConfig(ctx, database.Client, weekly.ID)
	if err != nil || !equalJSON(fromDB.Price, weekly.Price) {
		t.Fatalf("stored model: %+v, %v", fromDB.Price, err)
	}
	value = save(fromDB)
	if value.PriceVersion != weekly.PriceVersion {
		t.Fatalf("saving identical prices changed version: %d to %d", weekly.PriceVersion, value.PriceVersion)
	}
	rule := &value.Price.WeeklySchedule.Rules[0]
	rule.TimeRanges = []WeeklyPriceTimeRange{{StartTime: rule.StartTime, EndTime: rule.EndTime}}
	rule.StartTime, rule.EndTime = "", ""
	value = save(value)
	if value.PriceVersion != weekly.PriceVersion || !equalJSON(value.Price, weekly.Price) {
		t.Fatalf("saving legacy price with a single time range changed pricing: %+v", value.Price)
	}
	ranges := []WeeklyPriceTimeRange{{StartTime: "08:00", EndTime: "10:00"}, {StartTime: "16:00", EndTime: "18:00"}}
	value.Price.WeeklySchedule.Rules[0].TimeRanges = ranges
	multiple := save(value)
	if multiple.PriceVersion <= weekly.PriceVersion || !slices.Equal(multiple.Price.WeeklySchedule.Rules[0].TimeRanges, ranges) {
		t.Fatalf("saving multiple time ranges: %+v", multiple)
	}
	version, err = database.ModelPrice.Get(ctx, multiple.PriceVersion)
	if err != nil {
		t.Fatal(err)
	}
	fromVersion = Price{}
	if err := json.Unmarshal([]byte(version.Price), &fromVersion); err != nil || !equalJSON(&fromVersion, multiple.Price) {
		t.Fatalf("stored multi-range version: %s, %v", version.Price, err)
	}
	fromDB, err = modelConfig(ctx, database.Client, multiple.ID)
	if err != nil || !equalJSON(fromDB.Price, multiple.Price) {
		t.Fatalf("stored multi-range model: %+v, %v", fromDB.Price, err)
	}
	value = save(fromDB)
	if value.PriceVersion != multiple.PriceVersion {
		t.Fatalf("saving identical ranges changed version: %d to %d", multiple.PriceVersion, value.PriceVersion)
	}
	value.Price = &base
	preserved := save(value)
	if preserved.PriceVersion != multiple.PriceVersion || !equalJSON(preserved.Price, multiple.Price) {
		t.Fatalf("saving with no schedule changed pricing: %+v", preserved.Price)
	}
	value = preserved
	clearing := base
	clearing.WeeklySchedule = &WeeklyPriceSchedule{}
	value.Price = &clearing
	cleared := save(value)
	if cleared.PriceVersion <= multiple.PriceVersion || !equalJSON(cleared.Price, fixed.Price) {
		t.Fatalf("clearing schedule: %+v", cleared)
	}
	cleared.Price = nil
	unpriced := save(cleared)
	if unpriced.PriceVersion != 0 || unpriced.Price != nil {
		t.Fatalf("unpriced model: %+v", unpriced)
	}
}
