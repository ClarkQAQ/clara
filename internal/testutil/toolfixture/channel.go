package toolfixture

import (
	"testing"

	"clara/internal/audit"
	"clara/internal/billing"
	"clara/internal/db/entstore"
	"clara/internal/runtimesettings"
	"clara/internal/secret"
	"clara/internal/testutil"
	"clara/internal/toolchannel"
)

func Enable(t *testing.T, db *entstore.Store, ch toolchannel.Channel) *toolchannel.Service {
	t.Helper()
	ctx := t.Context()
	actor := audit.Actor{Identity: "fixture"}
	settings, err := runtimesettings.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secret.New(testutil.SecretsConfigKey)
	if err != nil {
		t.Fatal(err)
	}
	svc := &toolchannel.Service{Wallet: billing.Service{DB: db, Currency: "CNY"}, Settings: settings, Secrets: box}
	ch.Enabled = true
	if ch.Name == "" {
		ch.Name = ch.Provider
	}
	if ch.Secret == "" && ch.Provider == "deepseek" {
		ch.Secret = "test-key"
	}
	saved, err := svc.Put(ctx, actor, ch, &ch.Secret)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := svc.Wallet.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	right := billing.ToolRight{ChannelID: saved.ID}
	_, err = settings.Update(ctx, actor, settings.Current().Revision, func(v *runtimesettings.Values) error {
		switch saved.Kind {
		case toolchannel.Search:
			v.Tools.Search = true
			catalog.Base.Search = right
		case toolchannel.Document:
			v.Tools.Document = true
			catalog.Base.Document = right
		case toolchannel.Speech:
			v.Tools.Speech = true
			catalog.Base.Speech = right
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Wallet.SaveCatalog(ctx, actor, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	return svc
}
