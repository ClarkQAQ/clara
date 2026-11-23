package calendar

import (
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"clara-cloud/internal/apperror"
)

const defaultTimezone = "Asia/Shanghai"

func invalid(reason, message string) error {
	return apperror.Wrap(ErrInvalid, reason, message, nil)
}

func loadTimezone(name string) (*time.Location, error) {
	if !validToken(name) || name == "Local" || strings.HasPrefix(name, "right/") || strings.HasPrefix(name, "posix/") {
		return nil, invalid("calendar_timezone_invalid", "Select a valid calendar time zone")
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, invalid("calendar_timezone_invalid", "Select a valid calendar time zone")
	}
	return location, nil
}

func parseDate(value string) (time.Time, error) {
	date, err := time.Parse(time.DateOnly, value)
	if err != nil || date.Year() < 1 || date.Format(time.DateOnly) != value {
		return time.Time{}, invalid("calendar_date_invalid", "Enter a valid date")
	}
	return date, nil
}

type instantRange struct {
	from, until time.Time
}

// dateWindows projects a civil range onto UTC, including a second interval
// when a transition repeats the end of the previous date across midnight.
func dateWindows(from, until time.Time, location *time.Location) []instantRange {
	var ranges []instantRange
	stop := until.Add(48 * time.Hour)
	for segment := from.Add(-48 * time.Hour); segment.Before(stop); {
		local := segment.In(location)
		_, seconds := local.Zone()
		_, end := local.ZoneBounds()
		if end.IsZero() || end.After(stop) {
			end = stop
		} else if !end.After(segment) {
			// The POSIX extension can report its year boundary one day early in leap years.
			end = time.Date(segment.UTC().Year()+1, time.January, 1, 0, 0, 0, 0, time.UTC)
			if end.After(stop) {
				end = stop
			}
		}
		offset := time.Duration(seconds) * time.Second
		start, finish := from.Add(-offset), until.Add(-offset)
		if start.Before(segment) {
			start = segment
		}
		if finish.After(end) {
			finish = end
		}
		if start.Before(finish) {
			last := len(ranges) - 1
			if last >= 0 && ranges[last].until.Equal(start) {
				ranges[last].until = finish
			} else {
				ranges = append(ranges, instantRange{from: start, until: finish})
			}
		}
		segment = end
	}
	return ranges
}

func validInstant(at int64) bool {
	year := time.UnixMilli(at).UTC().Year()
	return year >= 1 && year <= 9999
}

func validToken(value string) bool {
	return value != "" && len(value) <= 256 && utf8.ValidString(value) &&
		strings.IndexFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) == -1
}

func validText(value string, maxRunes int) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= maxRunes && !strings.ContainsRune(value, '\x00')
}

func validLine(value string, maxRunes int) bool {
	return validText(value, maxRunes) && strings.IndexFunc(value, unicode.IsControl) == -1
}
