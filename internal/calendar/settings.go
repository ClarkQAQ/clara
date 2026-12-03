package calendar

import (
	"context"
	"time"

	"clara/internal/db/ent"
	accountentity "clara/internal/db/ent/account"
	"clara/internal/db/ent/accountpreference"
	"clara/internal/db/entstore"
)

func checkAccount(ctx context.Context, client *ent.Client, account string) error {
	exists, err := client.Account.Query().Where(accountentity.IDEQ(account), accountentity.DisabledEQ(false)).Exist(ctx)
	if err == nil && !exists {
		return ErrNotFound
	}
	return err
}

func (s *Service) lockAccount(ctx context.Context, tx *ent.Tx, account string) error {
	row, err := s.db.LockAccount(ctx, tx, account)
	if ent.IsNotFound(err) || err == nil && row.Disabled {
		return ErrNotFound
	}
	return err
}

func (s *Service) GetSettings(ctx context.Context, account string) (Settings, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	var settings Settings
	err := s.db.Read(ctx, func(tx *ent.Tx) error {
		if err := checkAccount(ctx, tx.Client(), account); err != nil {
			return err
		}
		var err error
		settings, _, err = readSettings(ctx, tx.Client(), account, s.now())
		return err
	})
	return settings, err
}

func readSettings(ctx context.Context, client *ent.Client, account string, now time.Time) (Settings, *time.Location, error) {
	row, err := client.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return Settings{}, nil, err
	}
	settings := Settings{Timezone: defaultTimezone}
	if row != nil {
		settings.Version = row.CalendarVersion
		settings.ShowLunar = row.CalendarShowLunar
		if row.CalendarTimezone != "" {
			settings.Timezone = row.CalendarTimezone
		}
	}
	location, err := loadTimezone(settings.Timezone)
	if err != nil {
		return Settings{}, nil, err
	}
	settings.Today = now.In(location).Format(time.DateOnly)
	return settings, location, nil
}

func (s *Service) UpdateSettings(ctx context.Context, account string, version int64, timezone string, showLunar bool) (Settings, error) {
	location, err := loadTimezone(timezone)
	if err != nil {
		return Settings{}, err
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	err = s.db.Write(ctx, func(tx *ent.Tx) error {
		if err := s.lockAccount(ctx, tx, account); err != nil {
			return err
		}
		row, err := tx.AccountPreference.Query().Where(accountpreference.AccountIDEQ(account)).Only(ctx)
		if ent.IsNotFound(err) {
			if version != 0 {
				return ErrConflict
			}
			return tx.AccountPreference.Create().SetAccountID(account).SetCalendarTimezone(timezone).
				SetCalendarShowLunar(showLunar).SetCalendarVersion(1).Exec(ctx)
		}
		if err != nil {
			return err
		}
		if version != row.CalendarVersion {
			return ErrConflict
		}
		return tx.AccountPreference.UpdateOneID(row.ID).SetCalendarTimezone(timezone).
			SetCalendarShowLunar(showLunar).AddCalendarVersion(1).Exec(ctx)
	})
	if err != nil {
		return Settings{}, err
	}
	return Settings{Timezone: timezone, Today: s.now().In(location).Format(time.DateOnly), ShowLunar: showLunar, Version: version + 1}, nil
}
