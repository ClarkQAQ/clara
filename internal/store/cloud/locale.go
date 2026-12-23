package cloud

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/accountpreference"
	"clara/internal/i18n"
)

func AccountMessages(ctx context.Context, preferences *ent.AccountPreferenceClient, account string) (i18n.Catalog, error) {
	locale, err := preferences.Query().Where(accountpreference.AccountIDEQ(account)).
		Select(accountpreference.FieldLocale).String(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	return i18n.ForLocale(locale), nil
}
