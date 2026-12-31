package toolfixture

import (
	"testing"

	"clara/internal/secret"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/channels/cloud/tools"
	store "clara/internal/store/cloud"
	"clara/internal/testutil"
)

func Enable(t *testing.T, db *store.Store, ch toolchannel.Channel) *toolchannel.Service {
	t.Helper()
	ctx := t.Context()
	actor := audit.Actor{Identity: "fixture"}
	box, err := secret.New(testutil.SecretsConfigKey)
	if err != nil {
		t.Fatal(err)
	}
	svc := &toolchannel.Service{Wallet: billing.Service{DB: db, Currency: "CNY"}, Secrets: box}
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
	rights := &catalog.Tiers[0].Rights
	switch saved.Kind {
	case toolchannel.MCP:
		rights.MCPChannelIDs = append(rights.MCPChannelIDs, saved.ID)
	case toolchannel.Search:
		rights.Search = right
	case toolchannel.Image:
		rights.Image = right
	case toolchannel.Document:
		rights.Document = right
	case toolchannel.Speech:
		rights.Speech = right
	case toolchannel.ASR:
		rights.ASR = &right
	}
	if _, err := svc.Wallet.SaveCatalog(ctx, actor, catalog.Revision, catalog); err != nil {
		t.Fatal(err)
	}
	return svc
}
