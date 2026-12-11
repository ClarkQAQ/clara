package auth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"testing"
	"time"

	"clara/internal/audit"
	"clara/internal/config"
	"clara/internal/db/ent"
	"clara/internal/db/entstore"
	"clara/internal/secret"
	"clara/internal/testutil/postgresfixture"
)

const backupTestIssuer = "https://auth.example.test"
const backupTestOrigin = "https://clara.example.test"

func backupAuthFixture(t *testing.T, databaseURL string, key byte) (Service, *secret.Box) {
	t.Helper()
	db, err := entstore.Initialize(t.Context(), entstore.Config{DataRoot: t.TempDir(), DatabaseURL: databaseURL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	encodedKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{key}, 32))
	box, err := secret.New(encodedKey)
	if err != nil {
		t.Fatal(err)
	}
	return Service{DB: db, Config: config.Env{Registration: true, SessionTTL: time.Hour, Passkeys: true, SecretsConfigKey: encodedKey}}, box
}

func backupActor(t *testing.T, service Service, email string) (audit.Actor, string) {
	t.Helper()
	account, err := service.Register(t.Context(), email, "initial backup password")
	if err != nil {
		t.Fatal(err)
	}
	token, err := service.Issue(t.Context(), account.ID)
	if err != nil {
		t.Fatal(err)
	}
	return audit.Actor{Identity: account.ID}, "Bearer " + token
}

func TestAccountBackupRoundTrip(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { exerciseAccountBackupRoundTrip(t, "", "") })
	t.Run("PostgreSQL", func(t *testing.T) {
		exerciseAccountBackupRoundTrip(t, postgresfixture.DSN(t), postgresfixture.DSN(t))
	})
}

func exerciseAccountBackupRoundTrip(t *testing.T, sourceDSN, targetDSN string) {
	t.Helper()
	ctx := t.Context()
	source, sourceBox := backupAuthFixture(t, sourceDSN, 1)
	actor, bearer := backupActor(t, source, "owner@example.test")
	if err := source.DB.OIDCIdentity.Create().SetAccountID(actor.Identity).SetIssuer(backupTestIssuer).SetSubject("owner").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	apiToken, _, err := source.RotateKey(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	if err := source.VerifySecurityPassword(ctx, bearer, "initial backup password"); err != nil {
		t.Fatal(err)
	}
	passkeys, err := NewPasskeys(source, source.Config, sourceBox)
	if err != nil {
		t.Fatal(err)
	}
	keys := passkeys.ForOrigin(backupTestOrigin)
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	device := testPasskey{public: public, private: private, id: []byte("backup key"), handle: passkeyUser{account: &ent.Account{ID: actor.Identity}}.WebAuthnID()}
	registration, err := keys.BeginRegistration(ctx, bearer)
	if err != nil {
		t.Fatal(err)
	}
	keyInfo, err := keys.FinishRegistration(ctx, bearer, registration.ID, "Backup key", device.registration(t, keys, registration))
	if err != nil {
		t.Fatal(err)
	}
	var values []BackupAccount
	if err := source.DB.Read(ctx, func(tx *ent.Tx) error {
		var err error
		values, err = source.ExportBackupAccounts(ctx, tx, sourceBox)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(payload, []byte(apiToken)) || bytes.Contains(payload, []byte("initial backup password")) {
		t.Fatal("backup includes a raw user credential")
	}
	values = nil
	if err := json.Unmarshal(payload, &values, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	target, targetBox := backupAuthFixture(t, targetDSN, 2)
	targetActor, targetBearer := backupActor(t, target, "bootstrap@example.test")
	preview := func(values []BackupAccount, overwrite bool, box *secret.Box, rpID string) AccountBackupPlan {
		t.Helper()
		var plan AccountBackupPlan
		if err := target.DB.Read(ctx, func(tx *ent.Tx) error {
			var err error
			plan, err = target.PlanBackupAccounts(ctx, tx, box, targetActor, values, overwrite, []string{backupTestIssuer}, rpID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return plan
	}
	if plan := preview(values, false, nil, keys.RPID()); len(plan.Issues) != 1 || !plan.Issues[0].Blocking || plan.Issues[0].Reason != "account_backup_passkey_key_required" {
		t.Fatalf("missing deployment key: %+v", plan.Issues)
	}
	if plan := preview(values, false, targetBox, "other.example.test"); len(plan.Issues) != 1 || plan.Issues[0].Blocking || plan.Issues[0].Reason != "account_backup_rp_id_mismatch" {
		t.Fatalf("different relying party: %+v", plan.Issues)
	}
	plan := preview(values, false, targetBox, keys.RPID())
	if plan.Created != 1 || plan.Updated != 0 || plan.Skipped != 0 || len(plan.Issues) != 0 || len(plan.Fingerprint) != 64 {
		t.Fatalf("create preview: %d created, %d updated, %d skipped, %+v", plan.Created, plan.Updated, plan.Skipped, plan.Issues)
	}
	if _, err := target.DB.Account.Get(ctx, actor.Identity); !ent.IsNotFound(err) {
		t.Fatalf("preview changed the database: %v", err)
	}
	apply := func(values []BackupAccount, overwrite bool, addDefaults func(string) error) error {
		return target.DB.Write(ctx, func(tx *ent.Tx) error {
			if err := target.DB.LockInstallation(ctx, tx); err != nil {
				return err
			}
			plan, err := target.PlanBackupAccounts(ctx, tx, targetBox, targetActor, values, overwrite, []string{backupTestIssuer}, keys.RPID())
			if err != nil {
				return err
			}
			return target.ApplyBackupAccounts(ctx, tx, targetBox, plan, addDefaults)
		})
	}
	failure := errors.New("default file upload failed")
	if err := apply(values, false, func(string) error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("restore after failed defaults: %v", err)
	}
	if _, err := target.DB.Account.Get(ctx, actor.Identity); !ent.IsNotFound(err) {
		t.Fatalf("restore survived rollback: %v", err)
	}
	if err := apply(values, false, nil); err != nil {
		t.Fatal(err)
	}
	if account, err := target.Login(ctx, values[0].Email, "initial backup password"); err != nil || account.ID != actor.Identity || !account.Admin {
		t.Fatalf("restored password login: %v, %v", account, err)
	}
	if accountID, err := target.AuthenticateKey(ctx, "Bearer "+apiToken); err != nil || accountID != actor.Identity {
		t.Fatalf("restored API key: %q, %v", accountID, err)
	}
	if _, err := target.AuthenticateSession(ctx, bearer); !errors.Is(err, ErrCredentials) {
		t.Fatalf("source session copied: %v", err)
	}
	if count, err := target.DB.OIDCIdentity.Query().Count(ctx); err != nil || count != 1 {
		t.Fatalf("restored OIDC bindings: %d, %v", count, err)
	}
	storedKey, err := target.DB.Passkey.Get(ctx, keyInfo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sourceBox.OpenText(passkeyScope(actor.Identity, keyInfo.ID), storedKey.Credential); err == nil {
		t.Fatal("passkey is still encrypted with the source key")
	}
	if plan := preview(values, true, targetBox, keys.RPID()); plan.Updated != 0 || plan.Skipped != 1 {
		t.Fatalf("unchanged overwrite: %d updated, %d skipped", plan.Updated, plan.Skipped)
	}
	activeKey, err := target.APIKey(ctx, actor.Identity)
	if err != nil || activeKey.Token == "" || activeKey.Token == apiToken {
		t.Fatalf("first read did not replace the digest-only API key: %v", err)
	}
	if _, err := target.AuthenticateKey(ctx, "Bearer "+apiToken); !errors.Is(err, ErrCredentials) {
		t.Fatalf("restored digest-only API key remains active after first read: %v", err)
	}
	if accountID, err := target.AuthenticateKey(ctx, "Bearer "+activeKey.Token); err != nil || accountID != actor.Identity {
		t.Fatalf("API key issued on first read: %q, %v", accountID, err)
	}
	if current, err := target.APIKey(ctx, actor.Identity); err != nil || current != activeKey {
		t.Fatalf("repeated read changed the API key: %v", err)
	}
	targetPasskeys, err := NewPasskeys(target, target.Config, targetBox)
	if err != nil {
		t.Fatal(err)
	}
	targetKeys := targetPasskeys.ForOrigin(backupTestOrigin)
	login, err := targetKeys.BeginLogin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, signedIn, err := targetKeys.FinishLogin(ctx, login.ID, device.assertion(t, targetKeys, login, targetKeys.Origin(), 1, true))
	if err != nil {
		t.Fatalf("restored passkey sign-in: %v", err)
	}
	grant, _, err := target.Grant(ctx, targetBearer, actor.Identity)
	if err != nil {
		t.Fatal(err)
	}
	updated := values[0]
	updated.Email = "restored@example.test"
	updated.APIKey = nil
	if err := apply([]BackupAccount{updated}, true, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := target.AuthenticateSession(ctx, "Bearer "+signedIn.Token); !errors.Is(err, ErrCredentials) {
		t.Fatalf("updated account session remains active: %v", err)
	}
	if _, _, err := target.Redeem(ctx, grant); !errors.Is(err, ErrCredentials) {
		t.Fatalf("updated account sign-in grant remains active: %v", err)
	}
	if _, err := target.AuthenticateKey(ctx, "Bearer "+activeKey.Token); !errors.Is(err, ErrCredentials) {
		t.Fatalf("overwritten relay API key remains active: %v", err)
	}
	replacement, err := target.APIKey(ctx, actor.Identity)
	if err != nil || replacement.Token == "" {
		t.Fatalf("replacement API key is missing after overwrite: %v", err)
	}
	if accountID, err := target.AuthenticateKey(ctx, "Bearer "+replacement.Token); err != nil || accountID != actor.Identity {
		t.Fatalf("replacement API key: %q, %v", accountID, err)
	}

	duplicate := values[0]
	duplicate.ID = "colliding_account"
	duplicate.Email = updated.Email
	if plan := preview([]BackupAccount{duplicate}, true, targetBox, keys.RPID()); plan.Skipped != 1 || plan.Issues[0].Reason != "account_backup_email_conflict" {
		t.Fatalf("email collision: %+v", plan.Issues)
	}
	duplicate.Email = "collision@example.test"
	if plan := preview([]BackupAccount{duplicate}, true, targetBox, keys.RPID()); plan.Skipped != 1 || plan.Issues[0].Reason != "account_backup_oidc_conflict" {
		t.Fatalf("OIDC collision: %+v", plan.Issues)
	}
	duplicate.OIDC = nil
	if plan := preview([]BackupAccount{duplicate}, true, targetBox, keys.RPID()); plan.Skipped != 1 || plan.Issues[0].Reason != "account_backup_passkey_conflict" {
		t.Fatalf("passkey collision: %+v", plan.Issues)
	}
	if plan := preview([]BackupAccount{updated, updated}, true, targetBox, keys.RPID()); !plan.Issues[len(plan.Issues)-1].Blocking {
		t.Fatalf("duplicate input: %+v", plan.Issues)
	}
	if plan := preview([]BackupAccount{{ID: targetActor.Identity, Email: "bootstrap@example.test", Disabled: true}}, true, targetBox, keys.RPID()); len(plan.Issues) != 1 || !plan.Issues[0].Blocking || plan.Issues[0].Reason != "account_backup_admin_protected" {
		t.Fatalf("administrator protection: %+v", plan.Issues)
	}
	if _, err := target.AuthenticateSession(ctx, targetBearer); err != nil {
		t.Fatalf("current administrator lost access: %v", err)
	}
	legacy := BackupAccount{ID: "legacy_account", Email: "legacy@example.test", PasswordHash: values[0].PasswordHash}
	if err := apply([]BackupAccount{legacy}, false, nil); err != nil {
		t.Fatal(err)
	}
	if info, err := target.APIKey(ctx, legacy.ID); err != nil || info.Token == "" {
		t.Fatalf("new account imported without an API key: %v", err)
	}
}

func TestAccountBackupPreservesReadableKeyForMatchingDigest(t *testing.T) {
	ctx := t.Context()
	service, box := backupAuthFixture(t, "", 1)
	actor, _ := backupActor(t, service, "owner@example.test")
	current, err := service.APIKey(ctx, actor.Identity)
	if err != nil || current.Token == "" {
		t.Fatalf("default API key is missing: %v", err)
	}
	if err := service.write(ctx, func(tx *ent.Tx) error {
		values, err := service.ExportBackupAccounts(ctx, tx, box)
		if err != nil {
			return err
		}
		values[0].APIKey.CreatedAt++
		plan, err := service.PlanBackupAccounts(ctx, tx, box, actor, values, true, nil, "")
		if err != nil {
			return err
		}
		if plan.Updated != 1 {
			t.Fatalf("timestamp change was not applied: %+v", plan.Issues)
		}
		return service.ApplyBackupAccounts(ctx, tx, box, plan, nil)
	}); err != nil {
		t.Fatal(err)
	}
	if updated, err := service.APIKey(ctx, actor.Identity); err != nil || updated.Token != current.Token || updated.CreatedAt != current.CreatedAt+1 {
		t.Fatalf("matching digest did not retain the token and update the timestamp: %v", err)
	}
}

func TestBackupPasswordValidationIsStatic(t *testing.T) {
	encoded, err := HashPassword("initial backup password")
	if err != nil || !validBackupPassword(encoded) || !validBackupPassword("") {
		t.Fatalf("valid backup password hash rejected: %v", err)
	}
	for _, hash := range []string{
		"argon2id$v=19$m=65536,t=0,p=4$MTIzNDU2Nzg$MTIzNDU2Nzg5MDEyMzQ1Ng",
		"argon2id$v=19$m=4294967295,t=3,p=4$MTIzNDU2Nzg$MTIzNDU2Nzg5MDEyMzQ1Ng",
		"argon2id$v=19$m=65536,t=3,p=0$MTIzNDU2Nzg$MTIzNDU2Nzg5MDEyMzQ1Ng",
		"argon2id$v=19$m=65536,t=3,p=4$MTIzNDU2Nzg$",
	} {
		if validBackupPassword(hash) {
			t.Error("invalid backup password hash accepted")
		}
	}
}
