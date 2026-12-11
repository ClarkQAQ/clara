package auth

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clara/internal/audit"
	"clara/internal/db/ent"
	entaccount "clara/internal/db/ent/account"
	"clara/internal/db/ent/apikey"
	"clara/internal/db/ent/emailchange"
	"clara/internal/db/ent/logingrant"
	"clara/internal/db/ent/oidcidentity"
	"clara/internal/db/ent/passkey"
	"clara/internal/db/ent/session"
	"clara/internal/secret"
	"fiatjaf.com/nostr"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/crypto/argon2"
)

type BackupAccount struct {
	ID           string               `json:"id"`
	Email        string               `json:"email"`
	NostrPubkey  string               `json:"nostr_pubkey,omitempty"`
	PasswordHash string               `json:"password_hash"`
	Admin        bool                 `json:"admin"`
	Disabled     bool                 `json:"disabled"`
	DisplayName  string               `json:"display_name,omitempty"`
	DetailsLive  bool                 `json:"details_live"`
	SpeechVoice  string               `json:"speech_voice,omitempty"`
	CreatedAt    int64                `json:"created_at"`
	OIDC         []BackupOIDCIdentity `json:"oidc_identities,omitempty"`
	Passkeys     []BackupPasskey      `json:"passkeys,omitempty"`
	APIKey       *BackupAPIKey        `json:"api_key,omitempty"`
}

type BackupOIDCIdentity struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
}

type BackupPasskey struct {
	ID         string              `json:"id"`
	RPID       string              `json:"rp_id"`
	Name       string              `json:"name"`
	CreatedAt  int64               `json:"created_at"`
	LastUsedAt int64               `json:"last_used_at"`
	Credential webauthn.Credential `json:"credential"`
}

type BackupAPIKey struct {
	Digest    string `json:"digest"`
	LastFour  string `json:"last_four"`
	CreatedAt int64  `json:"created_at"`
}

type BackupAccountIssue struct {
	ID       string `json:"id"`
	Reason   string `json:"reason"`
	Blocking bool   `json:"blocking"`
}

type AccountBackupPlan struct {
	Created, Updated, Skipped int
	Issues                    []BackupAccountIssue
	Fingerprint               string
	changes                   []backupAccountChange
}

type backupAccountChange struct {
	value    BackupAccount
	previous *BackupAccount
}

type storedBackupAccount struct {
	value    BackupAccount
	passkeys []*ent.Passkey
}

// VerifyBackupAdmin checks the current administrator session in the backup transaction.
func (s Service) VerifyBackupAdmin(ctx context.Context, tx *ent.Tx, authorization string) error {
	_, _, err := entAdminSession(ctx, tx, sessionDigest(authorization), time.Now().UnixMilli())
	return err
}

func (s Service) ExportBackupAccounts(ctx context.Context, tx *ent.Tx, box *secret.Box) ([]BackupAccount, error) {
	rows, err := readBackupAccountRows(ctx, tx)
	if err != nil {
		return nil, err
	}
	values := make([]BackupAccount, 0, len(rows))
	for _, row := range rows {
		value, err := row.backupAccount(box, true)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

func readBackupAccountRows(ctx context.Context, tx *ent.Tx) ([]*storedBackupAccount, error) {
	accounts, err := tx.Account.Query().Order(ent.Asc(entaccount.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]*storedBackupAccount, 0, len(accounts))
	byID := make(map[string]*storedBackupAccount, len(accounts))
	for _, account := range accounts {
		row := &storedBackupAccount{value: BackupAccount{
			ID: account.ID, Email: account.Email, NostrPubkey: account.NostrPubkey, PasswordHash: account.PasswordHash,
			Admin: account.Admin, Disabled: account.Disabled, DisplayName: account.DisplayName,
			DetailsLive: account.DetailsLive, SpeechVoice: account.SpeechVoice, CreatedAt: account.CreatedAt,
		}}
		byID[account.ID] = row
		rows = append(rows, row)
	}
	identities, err := tx.OIDCIdentity.Query().Order(ent.Asc(oidcidentity.FieldIssuer, oidcidentity.FieldSubject)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, identity := range identities {
		row := byID[identity.AccountID]
		row.value.OIDC = append(row.value.OIDC, BackupOIDCIdentity{Issuer: identity.Issuer, Subject: identity.Subject})
	}
	passkeys, err := tx.Passkey.Query().Order(ent.Asc(passkey.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range passkeys {
		row := byID[key.AccountID]
		row.passkeys = append(row.passkeys, key)
	}
	keys, err := tx.APIKey.Query().Select(apikey.FieldID, apikey.FieldAccountID, apikey.FieldLastFour, apikey.FieldCreatedAt).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		byID[key.AccountID].value.APIKey = &BackupAPIKey{Digest: key.ID, LastFour: key.LastFour, CreatedAt: key.CreatedAt}
	}
	return rows, nil
}

func (row *storedBackupAccount) backupAccount(box *secret.Box, includePublicKeys bool) (BackupAccount, error) {
	value := row.value
	var credentials []webauthn.Credential
	if includePublicKeys && len(row.passkeys) > 0 {
		user, err := (&Passkeys{box: box}).loadUser(&ent.Account{ID: value.ID}, row.passkeys)
		if err != nil {
			return BackupAccount{}, err
		}
		credentials = user.credentials
	}
	for i, key := range row.passkeys {
		entry := BackupPasskey{
			ID: key.ID, RPID: key.RpID, Name: key.Name, CreatedAt: key.CreatedAt,
			LastUsedAt: key.LastUsedAt,
		}
		if includePublicKeys {
			entry.Credential = credentials[i]
		}
		value.Passkeys = append(value.Passkeys, entry)
	}
	return value, nil
}

type backupAccountOwners struct {
	emails     map[string]string
	nostrKeys  map[string]string
	identities map[BackupOIDCIdentity]string
	passkeys   map[string]string
	apiKeys    map[string]string
}

func newBackupAccountOwners() backupAccountOwners {
	return backupAccountOwners{
		emails: map[string]string{}, nostrKeys: map[string]string{}, identities: map[BackupOIDCIdentity]string{},
		passkeys: map[string]string{}, apiKeys: map[string]string{},
	}
}

func (o backupAccountOwners) add(value BackupAccount) {
	if value.Email != "" {
		o.emails[strings.ToLower(value.Email)] = value.ID
	}
	if value.NostrPubkey != "" {
		o.nostrKeys[value.NostrPubkey] = value.ID
	}
	for _, identity := range value.OIDC {
		o.identities[identity] = value.ID
	}
	for _, key := range value.Passkeys {
		o.passkeys[key.ID] = value.ID
	}
	if value.APIKey != nil {
		o.apiKeys[value.APIKey.Digest] = value.ID
	}
}

func (o backupAccountOwners) conflict(value BackupAccount) string {
	if owner := o.emails[strings.ToLower(value.Email)]; owner != "" && owner != value.ID {
		return "account_backup_email_conflict"
	}
	if owner := o.nostrKeys[value.NostrPubkey]; owner != "" && owner != value.ID {
		return "account_backup_nostr_conflict"
	}
	for _, identity := range value.OIDC {
		if owner := o.identities[identity]; owner != "" && owner != value.ID {
			return "account_backup_oidc_conflict"
		}
	}
	for _, key := range value.Passkeys {
		if owner := o.passkeys[key.ID]; owner != "" && owner != value.ID {
			return "account_backup_passkey_conflict"
		}
	}
	if value.APIKey != nil {
		if owner := o.apiKeys[value.APIKey.Digest]; owner != "" && owner != value.ID {
			return "account_backup_api_key_conflict"
		}
	}
	return ""
}

func (s Service) PlanBackupAccounts(ctx context.Context, tx *ent.Tx, box *secret.Box, actor audit.Actor, values []BackupAccount, overwrite bool, issuers []string, rpID string) (AccountBackupPlan, error) {
	if len(values) == 0 {
		return AccountBackupPlan{}, nil
	}
	rows, err := readBackupAccountRows(ctx, tx)
	if err != nil {
		return AccountBackupPlan{}, err
	}
	var plan AccountBackupPlan
	target, incoming := newBackupAccountOwners(), newBackupAccountOwners()
	byID := make(map[string]*storedBackupAccount, len(rows))
	activeAdmins := 0
	for _, row := range rows {
		value := row.value
		byID[value.ID] = row
		target.add(value)
		for _, key := range row.passkeys {
			target.passkeys[key.ID] = value.ID
		}
		if value.Admin && !value.Disabled {
			activeAdmins++
		}
	}

	fingerprint := sha256.New()
	encode := json.NewEncoder(fingerprint)
	remainingAdmins := activeAdmins
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if !normalizeBackupAccount(&value) || seen[value.ID] || incoming.conflict(value) != "" {
			plan.issue(value.ID, "account_backup_invalid", true)
			continue
		}
		seen[value.ID] = true
		incoming.add(value)
		row := byID[value.ID]
		if row != nil && !overwrite {
			plan.skip(value.ID, "account_backup_exists")
			continue
		}
		if reason := target.conflict(value); reason != "" {
			plan.skip(value.ID, reason)
			continue
		}
		if box == nil && len(value.Passkeys) > 0 {
			plan.issue(value.ID, "account_backup_passkey_key_required", true)
			continue
		}
		change := backupAccountChange{value: value}
		if row != nil {
			previous, err := row.backupAccount(box, len(value.Passkeys) != 0)
			if err != nil {
				return AccountBackupPlan{}, err
			}
			previous.sortCredentials()
			if err := encode.Encode(previous); err != nil {
				return AccountBackupPlan{}, err
			}
			if reflect.DeepEqual(previous, value) {
				plan.skip(value.ID, "account_backup_exists")
				continue
			}
			change.previous = &previous
		}
		login := plan.checkLogin(value, issuers, rpID, s.NostrEnabled())
		if value.ID == actor.Identity || value.ID == actor.Origin {
			losesLogin := !login && change.previous != nil && backupCredentialsChanged(*change.previous, value)
			if !value.Admin || value.Disabled || losesLogin {
				plan.issue(value.ID, "account_backup_admin_protected", true)
				continue
			}
		}
		if change.previous == nil {
			plan.Created++
		} else {
			plan.Updated++
			if change.previous.Admin && !change.previous.Disabled {
				remainingAdmins--
			}
		}
		if value.Admin && !value.Disabled {
			remainingAdmins++
		}
		plan.changes = append(plan.changes, change)
	}
	if activeAdmins > 0 && remainingAdmins == 0 {
		plan.issue("", "account_backup_admin_protected", true)
	}
	if err := encode.Encode(plan); err != nil {
		return AccountBackupPlan{}, err
	}
	plan.Fingerprint = hex.EncodeToString(fingerprint.Sum(nil))
	return plan, nil
}

func (p *AccountBackupPlan) issue(id, reason string, blocking bool) {
	p.Issues = append(p.Issues, BackupAccountIssue{ID: id, Reason: reason, Blocking: blocking})
}

func (p *AccountBackupPlan) skip(id, reason string) {
	p.Skipped++
	p.issue(id, reason, false)
}

func (p *AccountBackupPlan) checkLogin(value BackupAccount, issuers []string, rpID string, nostrEnabled bool) bool {
	login := (value.PasswordHash != "" && value.Email != "") || (value.NostrPubkey != "" && nostrEnabled)
	if slices.ContainsFunc(value.OIDC, func(identity BackupOIDCIdentity) bool { return !slices.Contains(issuers, identity.Issuer) }) {
		p.issue(value.ID, "account_backup_oidc_unavailable", false)
	}
	if slices.ContainsFunc(value.Passkeys, func(key BackupPasskey) bool { return key.RPID != rpID }) {
		p.issue(value.ID, "account_backup_rp_id_mismatch", false)
	}
	login = login || slices.ContainsFunc(value.OIDC, func(identity BackupOIDCIdentity) bool { return slices.Contains(issuers, identity.Issuer) }) ||
		slices.ContainsFunc(value.Passkeys, func(key BackupPasskey) bool { return key.RPID == rpID })
	if !login && !value.Disabled {
		p.issue(value.ID, "account_backup_login_unavailable", false)
	}
	return login
}

func normalizeBackupAccount(value *BackupAccount) bool {
	if value.ID == "" || len(value.ID) > 128 || strings.IndexFunc(value.ID, unicode.IsControl) >= 0 ||
		value.CreatedAt < 0 || utf8.RuneCountInString(value.DisplayName) > 80 || strings.IndexFunc(value.DisplayName, unicode.IsControl) >= 0 ||
		!validBackupPassword(value.PasswordHash) || (value.Email == "" && value.PasswordHash != "") {
		return false
	}
	if value.Email != "" {
		email, err := normalizeEmail(value.Email)
		if err != nil {
			return false
		}
		value.Email = email
	}
	if value.NostrPubkey != "" {
		key, err := nostr.PubKeyFromHex(strings.ToLower(value.NostrPubkey))
		if err != nil {
			return false
		}
		value.NostrPubkey = key.Hex()
	}
	value.sortCredentials()
	for i, identity := range value.OIDC {
		if identity.Issuer == "" || identity.Subject == "" || i > 0 && value.OIDC[i-1] == identity {
			return false
		}
	}
	for i, key := range value.Passkeys {
		_, nameErr := normalizePasskeyName(key.Name)
		if key.RPID == "" || protocol.ValidateRPID(key.RPID) != nil || nameErr != nil ||
			key.CreatedAt < 0 || key.LastUsedAt < 0 || len(key.Credential.ID) == 0 || key.ID != base64.RawURLEncoding.EncodeToString(key.Credential.ID) ||
			i > 0 && value.Passkeys[i-1].ID == key.ID {
			return false
		}
		if _, err := webauthncose.ParsePublicKey(key.Credential.PublicKey); err != nil {
			return false
		}
	}
	if key := value.APIKey; key != nil {
		raw, err := hex.DecodeString(key.Digest)
		_, suffixErr := hex.DecodeString(key.LastFour)
		return err == nil && len(raw) == sha256.Size && key.Digest == strings.ToLower(key.Digest) &&
			suffixErr == nil && len(key.LastFour) == 4 && key.CreatedAt >= 0
	}
	return true
}

func (value *BackupAccount) sortCredentials() {
	value.OIDC = append([]BackupOIDCIdentity(nil), value.OIDC...)
	slices.SortFunc(value.OIDC, func(a, b BackupOIDCIdentity) int {
		return cmp.Or(cmp.Compare(a.Issuer, b.Issuer), cmp.Compare(a.Subject, b.Subject))
	})
	value.Passkeys = append([]BackupPasskey(nil), value.Passkeys...)
	slices.SortFunc(value.Passkeys, func(a, b BackupPasskey) int { return cmp.Compare(a.ID, b.ID) })
}

func validBackupPassword(encoded string) bool {
	if encoded == "" {
		return true
	}
	if len(encoded) > 256 {
		return false
	}
	params, ok := parsePasswordHash(encoded)
	if !ok || params.time < 1 || params.time > 8 || params.threads < 1 || params.threads > 8 ||
		params.memory < 8*uint32(params.threads) || params.memory > 256*1024 ||
		len(params.salt) < 8 || len(params.salt) > 64 || len(params.key) < 16 || len(params.key) > 64 {
		return false
	}
	return encoded == fmt.Sprintf("argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, params.memory, params.time, params.threads,
		base64.RawStdEncoding.EncodeToString(params.salt), base64.RawStdEncoding.EncodeToString(params.key))
}

func (s Service) ApplyBackupAccounts(ctx context.Context, tx *ent.Tx, box *secret.Box, plan AccountBackupPlan, initializeAccount func(string) error) error {
	for _, issue := range plan.Issues {
		if issue.Blocking {
			return fmt.Errorf("account restore blocked: %s", issue.Reason)
		}
	}
	for _, change := range plan.changes {
		value := change.value
		var previous BackupAccount
		if change.previous == nil {
			create := tx.Account.Create().SetID(value.ID).SetPasswordHash(value.PasswordHash).
				SetAdmin(value.Admin).SetDisabled(value.Disabled).SetDisplayName(value.DisplayName).
				SetDetailsLive(value.DetailsLive).SetSpeechVoice(value.SpeechVoice).SetCreatedAt(value.CreatedAt)
			if value.Email != "" {
				create.SetEmail(value.Email)
			}
			if value.NostrPubkey != "" {
				create.SetNostrPubkey(value.NostrPubkey)
			}
			if err := create.Exec(ctx); err != nil {
				return err
			}
			if initializeAccount != nil {
				if err := initializeAccount(value.ID); err != nil {
					return err
				}
			}
		} else {
			previous = *change.previous
			update := tx.Account.UpdateOneID(value.ID).SetPasswordHash(value.PasswordHash).
				SetAdmin(value.Admin).SetDisabled(value.Disabled).SetDisplayName(value.DisplayName).
				SetDetailsLive(value.DetailsLive).SetSpeechVoice(value.SpeechVoice).SetCreatedAt(value.CreatedAt)
			if value.Email == "" {
				update.ClearEmail()
			} else {
				update.SetEmail(value.Email)
			}
			if value.NostrPubkey == "" {
				update.ClearNostrPubkey()
			} else {
				update.SetNostrPubkey(value.NostrPubkey)
			}
			if err := update.Exec(ctx); err != nil {
				return err
			}
			if value.Disabled || previous.Admin && !value.Admin || backupCredentialsChanged(previous, value) {
				if err := revokeBackupAccountSessions(ctx, tx, value.ID); err != nil {
					return err
				}
			}
		}
		if err := s.restoreBackupCredentials(ctx, tx, box, previous, value); err != nil {
			return err
		}
	}
	return nil
}

func backupCredentialsChanged(previous, value BackupAccount) bool {
	if previous.Email != value.Email || previous.NostrPubkey != value.NostrPubkey || previous.PasswordHash != value.PasswordHash ||
		!slices.Equal(previous.OIDC, value.OIDC) || !slices.EqualFunc(previous.Passkeys, value.Passkeys, func(a, b BackupPasskey) bool {
		return a.ID == b.ID && a.RPID == b.RPID && bytes.Equal(a.Credential.PublicKey, b.Credential.PublicKey)
	}) {
		return true
	}
	if previous.APIKey != nil && value.APIKey != nil {
		return previous.APIKey.Digest != value.APIKey.Digest
	}
	return previous.APIKey != value.APIKey
}

func revokeBackupAccountSessions(ctx context.Context, tx *ent.Tx, id string) error {
	// Revoking a source session also removes its sign-in grants and desktop codes.
	if _, err := tx.Session.Delete().Where(session.Or(session.AccountIDEQ(id), session.OriginIDEQ(id))).Exec(ctx); err != nil {
		return err
	}
	if _, err := tx.LoginGrant.Delete().Where(logingrant.TargetIDEQ(id)).Exec(ctx); err != nil {
		return err
	}
	_, err := tx.EmailChange.Delete().Where(emailchange.AccountIDEQ(id)).Exec(ctx)
	return err
}

func (s Service) restoreBackupCredentials(ctx context.Context, tx *ent.Tx, box *secret.Box, previous, value BackupAccount) error {
	if !slices.Equal(previous.OIDC, value.OIDC) {
		if _, err := tx.OIDCIdentity.Delete().Where(oidcidentity.AccountIDEQ(value.ID)).Exec(ctx); err != nil {
			return err
		}
		for _, identity := range value.OIDC {
			if err := tx.OIDCIdentity.Create().SetAccountID(value.ID).SetIssuer(identity.Issuer).SetSubject(identity.Subject).Exec(ctx); err != nil {
				return err
			}
		}
	}
	if !reflect.DeepEqual(previous.Passkeys, value.Passkeys) {
		if _, err := tx.Passkey.Delete().Where(passkey.AccountIDEQ(value.ID)).Exec(ctx); err != nil {
			return err
		}
		keys := Passkeys{box: box}
		for _, valueKey := range value.Passkeys {
			ciphertext, err := keys.sealCredential(value.ID, valueKey.ID, &valueKey.Credential)
			if err != nil {
				return err
			}
			if err := tx.Passkey.Create().SetID(valueKey.ID).SetAccountID(value.ID).SetRpID(valueKey.RPID).
				SetName(valueKey.Name).SetCredential(ciphertext).SetCreatedAt(valueKey.CreatedAt).SetLastUsedAt(valueKey.LastUsedAt).Exec(ctx); err != nil {
				return err
			}
		}
	}
	key := value.APIKey
	if key != nil && previous.APIKey != nil && key.Digest == previous.APIKey.Digest {
		if *key == *previous.APIKey {
			return nil
		}
		return tx.APIKey.UpdateOneID(key.Digest).SetLastFour(key.LastFour).SetCreatedAt(key.CreatedAt).Exec(ctx)
	}
	if previous.APIKey != nil {
		if _, err := tx.APIKey.Delete().Where(apikey.AccountIDEQ(value.ID)).Exec(ctx); err != nil {
			return err
		}
	}
	if key != nil {
		return tx.APIKey.Create().SetAccountID(value.ID).SetID(key.Digest).SetLastFour(key.LastFour).SetCreatedAt(key.CreatedAt).Exec(ctx)
	}
	_, err := s.createAPIKey(ctx, tx, value.ID)
	return err
}
