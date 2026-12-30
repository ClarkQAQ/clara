package cloud

import (
	"testing"

	"clara/internal/testutil/postgresfixture"
)

func TestDeviceStatusUpgrade(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		checkDeviceStatusUpgrade(t, Config{DataRoot: t.TempDir()})
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		checkDeviceStatusUpgrade(t, Config{DataRoot: t.TempDir(), DatabaseURL: postgresfixture.DSN(t)})
	})
}

func checkDeviceStatusUpgrade(t *testing.T, cfg Config) {
	t.Helper()
	ctx := t.Context()
	open := func() *Store {
		db, err := Initialize(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	db := open()
	db.Account.Create().SetID("owner").SetEmail("user@example.test").SetPasswordHash("").SetCreatedAt(1).ExecX(ctx)
	db.DesktopDevice.Create().SetAccountID("owner").SetDeviceID("mac").SetName("Studio").SetLastSeenAt(10).ExecX(ctx)
	db.Device.Create().SetAccountID("owner").SetAlias("build").SetAddress("build:22").SetUsername("dev").
		SetFingerprint("").SetCheckedAt(20).SetConnected(true).ExecX(ctx)
	db.HostedTerminal.Create().SetAccountID("owner").SetID("pending").SetScheme("ssh").SetAlias("build").
		SetNumber(1).SetName("").SetStatus("closing").ExecX(ctx)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, pool, err := connect(cfg.DataRoot, cfg.DatabaseURL, false)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, statement := range []string{
		"ALTER TABLE desktop_devices DROP COLUMN status_spec",
		"ALTER TABLE desktop_devices DROP COLUMN spec_sampled_at",
		"ALTER TABLE desktop_devices DROP COLUMN status_snapshot",
		"ALTER TABLE desktop_devices DROP COLUMN status_checked_at",
		"ALTER TABLE devices DROP COLUMN status_spec",
		"ALTER TABLE devices DROP COLUMN spec_sampled_at",
		"ALTER TABLE devices DROP COLUMN status_snapshot",
		"ALTER TABLE devices DROP COLUMN status_checked_at",
		"ALTER TABLE devices DROP COLUMN last_seen_at",
		"ALTER TABLE hosted_terminals DROP COLUMN ssh_fingerprint",
		"ALTER TABLE hosted_terminals DROP COLUMN ssh_username",
	} {
		if _, err := pool.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	db = open()
	desktop := db.DesktopDevice.Query().OnlyX(ctx)
	ssh := db.Device.Query().OnlyX(ctx)
	window := db.HostedTerminal.GetX(ctx, "pending")
	if desktop.Name != "Studio" || desktop.LastSeenAt != 10 || desktop.StatusSpec != nil || desktop.SpecSampledAt != 0 ||
		desktop.StatusSnapshot != nil || desktop.StatusCheckedAt != 0 || ssh.StatusSnapshot != nil || ssh.StatusCheckedAt != 0 ||
		ssh.CheckedAt != 20 || !ssh.Connected || ssh.StatusSpec != nil || ssh.SpecSampledAt != 0 || ssh.LastSeenAt != 0 ||
		window.Alias != "build" || window.Status != "closing" || window.SSHFingerprint != "" || window.SSHUsername != "" {
		t.Fatalf("unexpected migrated records: %v %v %v", desktop, ssh, window)
	}
}
