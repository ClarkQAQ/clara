package requestlog

import (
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
