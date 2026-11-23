package channel

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/channelpairing"
	"clara-cloud/ent/conversation"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/apperror"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/db/entstore"
	"clara-code/pkg/util/id"
)

const (
	pairingAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	pairingLength   = 8
	pairingTTL      = 30 * time.Minute
)

var ErrBotNotConfigured = apperror.New("channel_bot_not_configured", "This channel has no configured bot")

type Pairing struct {
	ID, Code  string
	ExpiresAt int64
}

func (s *Service) CreatePairing(ctx context.Context, account, name string) (Pairing, error) {
	platform := channelbinding.Platform(name)
	if platform != channelbinding.PlatformTelegram && platform != channelbinding.PlatformWecom {
		return Pairing{}, agent.ErrInvalid
	}
	bot, configured := s.bots[platform]
	if !configured || s.key == nil {
		return Pairing{}, ErrBotNotConfigured
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	var pairing Pairing
	err := s.database.Write(ctx, func(tx *ent.Tx) error {
		if err := s.database.LockInstallation(ctx, tx); err != nil {
			return err
		}
		owner, err := s.database.LockAccount(ctx, tx, account)
		if err != nil {
			return err
		}
		if owner.Disabled {
			return agent.ErrInvalid
		}
		now := time.Now()
		if _, err := tx.ChannelPairing.Delete().Where(channelpairing.UsedAtEQ(0), channelpairing.ExpiresAtLT(now.Add(-24*time.Hour).UnixMilli())).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.ChannelPairing.Update().Where(channelpairing.AccountIDEQ(account), channelpairing.PlatformEQ(name),
			channelpairing.UsedAtEQ(0), channelpairing.ExpiresAtGT(now.UnixMilli())).SetExpiresAt(now.UnixMilli()).Save(ctx); err != nil {
			return err
		}
		for range 8 {
			code := randomPairingCode()
			hash := s.pairingHash(code)
			used, err := tx.ChannelPairing.Query().Where(channelpairing.CodeHashEQ(hash)).Exist(ctx)
			if err != nil {
				return err
			}
			if used {
				continue
			}
			pairing = Pairing{ID: id.New("pairing"), Code: code, ExpiresAt: now.Add(pairingTTL).UnixMilli()}
			return tx.ChannelPairing.Create().SetID(pairing.ID).SetAccountID(account).SetPlatform(name).
				SetBotID(bot.id).SetCodeHash(hash).SetExpiresAt(pairing.ExpiresAt).Exec(ctx)
		}
		return agent.ErrBusy
	})
	if err != nil {
		return Pairing{}, err
	}
	return pairing, nil
}

func (s *Service) CheckPairing(ctx context.Context, account, id string) (string, error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	row, err := s.database.ChannelPairing.Query().Where(channelpairing.IDEQ(id), channelpairing.AccountIDEQ(account)).Only(ctx)
	if err != nil {
		return "", err
	}
	bot, configured := s.bots[channelbinding.Platform(row.Platform)]
	if !configured || bot.id != row.BotID {
		return "expired", nil
	}
	if row.UsedAt != 0 {
		return "confirmed", nil
	}
	if row.ExpiresAt <= time.Now().UnixMilli() {
		return "expired", nil
	}
	return "pending", nil
}

func (s *Service) claimPairing(ctx context.Context, platform channelbinding.Platform, botID, peer, code string, canPair bool) (recognized bool, personalAgentName string, err error) {
	ctx = entstore.WithoutDebugLogging(ctx)
	row, err := s.database.ChannelPairing.Query().Where(channelpairing.CodeHashEQ(s.pairingHash(code))).Only(ctx)
	if ent.IsNotFound(err) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if !canPair || row.Platform != string(platform) || row.BotID != botID || row.UsedAt != 0 || row.ExpiresAt <= time.Now().UnixMilli() {
		return true, "", nil
	}
	err = s.database.Write(ctx, func(tx *ent.Tx) error {
		if err := s.database.LockInstallation(ctx, tx); err != nil {
			return err
		}
		current, err := tx.ChannelPairing.Get(ctx, row.ID)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		owner, err := s.database.LockAccount(ctx, tx, current.AccountID)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		if owner.Disabled || current.UsedAt != 0 || current.ExpiresAt <= now {
			return nil
		}
		occupied, err := tx.ChannelBinding.Query().Where(channelbinding.PlatformEQ(platform), channelbinding.BotIDEQ(botID), channelbinding.PeerEQ(peer)).Exist(ctx)
		if err != nil || occupied {
			return err
		}
		version := id.New("route")
		if err := tx.ChannelBinding.Create().SetID(id.New("binding")).SetAccountID(owner.ID).SetPlatform(platform).
			SetBotID(botID).SetPeer(peer).SetCredential([]byte(version)).SetCredentialHash(version).SetEnabled(true).Exec(ctx); err != nil {
			return err
		}
		if err := tx.ChannelPairing.UpdateOneID(current.ID).SetUsedAt(now).Exec(ctx); err != nil {
			return err
		}
		personal := tx.Conversation.Query().Where(conversation.AccountIDEQ(owner.ID), conversation.KindEQ(conversation.KindClara))
		name, err := personal.Select(conversation.FieldTitle).String(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if name == "" {
			name = agent.DefaultPersonalAgentName
		}
		personalAgentName = name
		return nil
	})
	if err != nil {
		return true, "", err
	}
	return true, personalAgentName, nil
}

func randomPairingCode() string {
	var data [pairingLength]byte
	rand.Read(data[:])
	for i, number := range data {
		data[i] = pairingAlphabet[int(number)%len(pairingAlphabet)]
	}
	return string(data[:])
}

func (s *Service) pairingHash(code string) string {
	hash := hmac.New(sha256.New, []byte(s.config.SecretsConfigKey))
	hash.Write([]byte("channel-pairing:" + code))
	return hex.EncodeToString(hash.Sum(nil))
}

func inboundPairingCode(platform channelbinding.Platform, message wire.Inbound) string {
	text := strings.ToUpper(strings.TrimSpace(message.PairingText))
	if platform == channelbinding.PlatformWecom && message.Group && strings.HasPrefix(text, "@") {
		words := strings.Fields(text)
		text = words[len(words)-1]
	}
	if len(text) != pairingLength {
		return ""
	}
	for _, character := range text {
		if !strings.ContainsRune(pairingAlphabet, character) {
			return ""
		}
	}
	return text
}
