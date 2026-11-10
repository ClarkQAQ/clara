package requestlog

import (
	"context"
	"strings"
	"time"
	_ "time/tzdata"
)

const CalendarDays = 365

type Day struct {
	Date          string
	Count, Tokens int64
}

func CalendarBounds(location *time.Location, requested string, f Filter, now time.Time) (time.Time, time.Time, error) {
	day := func(value time.Time) time.Time {
		y, m, d := value.In(location).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, location)
	}
	latest := day(now)
	if f.Until > 0 {
		latest = day(time.UnixMilli(f.Until - 1))
	}
	if requested != "" {
		end, err := time.ParseInLocation(time.DateOnly, requested, location)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		if end.Before(latest) {
			latest = end
		}
	}
	first := latest.AddDate(0, 0, 1-CalendarDays)
	if f.From > 0 {
		start := day(time.UnixMilli(f.From))
		if start.After(first) {
			first = start
		}
	}
	return first, latest.AddDate(0, 0, 1), nil
}

func dailyUsage(ctx context.Context, q queryer, f Filter, from, until time.Time) ([]Day, error) {
	var values []string
	var args []any
	for day := from; day.Before(until); day = day.AddDate(0, 0, 1) {
		values = append(values, "(?,?,?)")
		args = append(args, day.Format(time.DateOnly), day.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli())
	}
	if len(values) == 0 {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, "WITH days(date,start,until) AS (VALUES "+strings.Join(values, ",")+") "+
		"SELECT date,count(r.sequence),coalesce(sum(r.tokens),0) FROM days LEFT JOIN request_logs r "+
		"ON r.created_at>=days.start AND r.created_at<days.until AND "+where+" GROUP BY date ORDER BY date",
		append(args, f.args()...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Day
	for rows.Next() {
		var day Day
		if err := rows.Scan(&day.Date, &day.Count, &day.Tokens); err != nil {
			return nil, err
		}
		result = append(result, day)
	}
	return result, rows.Err()
}
