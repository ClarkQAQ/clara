package localtime

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Load resolves an explicit time zone without falling back to the host's local time.
func Load(name string) (*time.Location, error) {
	if name == "" || name == "Local" || len(name) > 256 || !utf8.ValidString(name) ||
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 ||
		strings.HasPrefix(name, "right/") || strings.HasPrefix(name, "posix/") {
		return nil, errors.New("select a valid time zone")
	}
	return time.LoadLocation(name)
}

func DateTime(at time.Time) string {
	return at.Local().Format(time.DateTime)
}

func Zone(at time.Time) string {
	return zone(at.Local())
}

func zone(at time.Time) string {
	offset := "UTC" + at.Format("-07:00")
	name := at.Location().String()
	if name == "UTC" {
		return "UTC (+00:00)"
	}
	if strings.Contains(name, "/") {
		return name + " (" + offset + ")"
	}
	return offset
}
