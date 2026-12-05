package accounttimezone

import (
	"context"
	"errors"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"clara/internal/db/ent"
	"clara/internal/db/ent/accountpreference"
)

const Default = "Asia/Shanghai"

func Name(stored string) string {
	if stored == "" {
		return Default
	}
	return stored
}

func Load(name string) (*time.Location, error) {
	if name == "" || name == "Local" || len(name) > 256 || !utf8.ValidString(name) ||
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 ||
		strings.HasPrefix(name, "right/") || strings.HasPrefix(name, "posix/") {
		return nil, errors.New("select a valid time zone")
	}
	return time.LoadLocation(name)
}

func Read(ctx context.Context, client *ent.Client, account string) (*time.Location, error) {
	row, err := client.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).
		Select(accountpreference.FieldCalendarTimezone).Only(ctx)
	if ent.IsNotFound(err) {
		return Load(Default)
	}
	if err != nil {
		return nil, err
	}
	return Load(Name(row.CalendarTimezone))
}
