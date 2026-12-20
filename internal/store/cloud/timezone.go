package cloud

import (
	"context"
	"time"
	_ "time/tzdata"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	"clara/pkg/util/localtime"
)

func AccountTimezoneName(preference *ent.AccountPreference) string {
	if preference == nil || preference.CalendarTimezone == "" {
		return "Asia/Shanghai"
	}
	return preference.CalendarTimezone
}

func AccountTimezone(ctx context.Context, preferences *ent.AccountPreferenceClient, account string) (*time.Location, error) {
	row, err := preferences.Query().Where(accountpreference.AccountIDEQ(account)).
		Select(accountpreference.FieldCalendarTimezone).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	return localtime.Load(AccountTimezoneName(row))
}
