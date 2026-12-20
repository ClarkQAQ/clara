package device

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"strings"
	"time"
	"unicode"

	"clara/internal/db/ent"
	"clara/internal/db/ent/device"
	"clara/internal/db/ent/sshkey"
	"clara/pkg/util/id"
	"golang.org/x/crypto/ssh"
)

const defaultKeyName = "Default key"

func publicKeys(query *ent.SSHKeyQuery, accountID string) *ent.SSHKeySelect {
	return query.Where(sshkey.AccountIDEQ(accountID)).
		Order(sshkey.ByCreatedAt(), sshkey.ByID()).
		Select(sshkey.FieldID, sshkey.FieldName, sshkey.FieldPublicKey, sshkey.FieldFingerprint, sshkey.FieldCreatedAt)
}

func (s *Service) Keys(ctx context.Context, accountID string) ([]*ent.SSHKey, error) {
	keys, err := publicKeys(s.DB.SSHKey.Query(), accountID).All(ctx)
	if err != nil || len(keys) != 0 {
		return keys, err
	}
	err = s.write(ctx, accountID, func(tx *ent.Tx) error {
		var err error
		keys, err = s.ensureKeys(ctx, tx, accountID)
		return err
	})
	return keys, err
}

func (s *Service) ensureKeys(ctx context.Context, tx *ent.Tx, accountID string) ([]*ent.SSHKey, error) {
	keys, err := publicKeys(tx.SSHKey.Query(), accountID).All(ctx)
	if err != nil || len(keys) != 0 {
		return keys, err
	}
	key, err := s.createKey(ctx, tx, accountID, defaultKeyName)
	if err != nil {
		return nil, err
	}
	return []*ent.SSHKey{key}, nil
}

func (s *Service) CreateKey(ctx context.Context, accountID, name string) (*ent.SSHKey, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 240 || strings.ContainsFunc(name, unicode.IsControl) {
		return nil, fmt.Errorf("%w: invalid SSH key name", ErrInvalid)
	}
	var key *ent.SSHKey
	details := map[string]any{"name": name}
	err := s.change(ctx, accountID, "account.ssh_key.create", details, func(tx *ent.Tx) error {
		var err error
		key, err = s.createKey(ctx, tx, accountID, name)
		if err == nil {
			details["key_id"] = key.ID
		}
		return err
	})
	return key, err
}

func (s *Service) createKey(ctx context.Context, tx *ent.Tx, accountID, name string) (*ent.SSHKey, error) {
	keyID := id.New("sshkey")
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	publicKey, err := ssh.NewPublicKey(public)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(private, "clara-cloud")
	if err != nil {
		return nil, err
	}
	ciphertext, err := s.key.SealText(keyScope(accountID, keyID), string(pem.EncodeToMemory(block)))
	if err != nil {
		return nil, err
	}
	key, err := tx.SSHKey.Create().SetID(keyID).SetAccountID(accountID).SetName(name).
		SetPublicKey(strings.TrimSpace(string(ssh.MarshalAuthorizedKey(publicKey)))).
		SetFingerprint(ssh.FingerprintSHA256(publicKey)).SetPrivateKey(ciphertext).
		SetCreatedAt(time.Now().UnixMilli()).Save(ctx)
	if err != nil {
		return nil, err
	}
	key.PrivateKey = nil
	return key, nil
}

func (s *Service) DeleteKey(ctx context.Context, accountID, keyID string) error {
	if keyID == "" {
		return fmt.Errorf("%w: missing SSH key ID", ErrInvalid)
	}
	return s.change(ctx, accountID, "account.ssh_key.delete", map[string]any{"key_id": keyID}, func(tx *ent.Tx) error {
		inUse, err := tx.Device.Query().Where(device.AccountIDEQ(accountID), device.KeyIDEQ(keyID)).Exist(ctx)
		if err != nil {
			return err
		}
		if inUse {
			return ErrKeyInUse
		}
		return tx.SSHKey.DeleteOneID(keyID).Where(sshkey.AccountIDEQ(accountID)).Exec(ctx)
	})
}

func keyScope(accountID, keyID string) string {
	return "device:ssh-key:" + keyID + ":" + accountID
}
