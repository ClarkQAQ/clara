package channel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/account"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/channelpairing"
	"clara/internal/agent/host"
	"clara/internal/blob"
	"clara/internal/channel/telegram"
	"clara/internal/channel/wire"
	"clara/internal/config"
	"clara/internal/relay"
	"clara/internal/secret"
	store "clara/internal/store/cloud"
)

type telegramBot struct {
	id      string
	adapter wire.SharedAdapter
	state   *telegram.State
}

func configureTelegram(cfg config.Env, database *store.Store, key *secret.Box, log *slog.Logger, blobs *blob.Store) telegramBot {
	token := strings.TrimSpace(cfg.TelegramBotToken)
	prefix, _, _ := strings.Cut(token, ":")
	botID, _ := strconv.ParseInt(prefix, 10, 64)
	options := telegram.Options{APIID: cfg.TelegramAPIID, APIHash: strings.TrimSpace(cfg.TelegramAPIHash), BotToken: token, BotID: botID, Limits: blobs.Limits}
	if blobs != nil {
		options.MaxUploadBytes = blobs.MaxUploadBytes
	}
	bot := telegramBot{state: telegram.NewState(database, key, options)}
	if botID > 0 {
		bot.id = strconv.FormatInt(botID, 10)
		bot.adapter = telegram.New(options, bot.state, log.With("platform", channelbinding.PlatformTelegram))
	}
	return bot
}

type BotPlatform struct {
	Platform string
	Username string
}

func (s *Service) BotPlatforms() []BotPlatform {
	if s.telegram.adapter == nil {
		return nil
	}
	return []BotPlatform{{Platform: string(channelbinding.PlatformTelegram), Username: s.telegram.adapter.Username()}}
}

// Prepare reconciles Telegram credentials and routes before workers start.
func (s *Service) Prepare(ctx context.Context) error {
	ctx = store.WithoutDebugLogging(ctx)
	return s.database.Write(ctx, func(tx *ent.Tx) error {
		if err := s.database.LockInstallation(ctx, tx); err != nil {
			return err
		}
		if err := s.telegram.state.Prepare(ctx, tx); err != nil {
			return err
		}
		botID := s.telegram.id
		now := time.Now().UnixMilli()
		staleTelegram := channelpairing.PlatformEQ(string(channelbinding.PlatformTelegram))
		if botID != "" {
			staleTelegram = channelpairing.And(staleTelegram, channelpairing.BotIDNEQ(botID))
		}
		_, err := tx.ChannelPairing.Update().Where(staleTelegram, channelpairing.BotIDNEQ(""),
			channelpairing.UsedAtEQ(0), channelpairing.ExpiresAtGT(now)).SetExpiresAt(now).Save(ctx)
		if err != nil {
			return err
		}
		rows, err := tx.ChannelBinding.Query().Where(
			channelbinding.PlatformEQ(channelbinding.PlatformTelegram), channelbinding.BotIDNEQ(""),
			channelbinding.Not(channelbinding.CredentialHashHasPrefix("retired:")),
		).Select(channelbinding.FieldID, channelbinding.FieldBotID, channelbinding.FieldEnabled).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			switch {
			case botID != "" && row.BotID != botID:
				if err := s.retireBotBinding(ctx, tx, row.ID); err != nil {
					return err
				}
			case botID == "" && row.Enabled:
				if err := tx.ChannelBinding.UpdateOneID(row.ID).SetEnabled(false).Exec(ctx); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Service) retireBotBinding(ctx context.Context, tx *ent.Tx, id string) error {
	retired := "retired:" + id
	if err := tx.ChannelBinding.UpdateOneID(id).SetEnabled(false).SetBotID("").SetCursor("").
		SetCredentialHash(retired).SetCredential([]byte(retired)).Exec(ctx); err != nil {
		return err
	}
	rows, err := tx.ChannelDelivery.Query().Where(channeldelivery.BindingIDEQ(id),
		channeldelivery.StateIn("pending", "interrupted", "sending")).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if _, err := setDeliveryState(ctx, tx, row, "canceled"); err != nil {
			return err
		}
	}
	_, err = tx.ChannelDelivery.Update().Where(channeldelivery.BindingIDEQ(id)).SetCredential([]byte(retired)).Save(ctx)
	return err
}

func (s *Service) botInbound(ctx context.Context, message wire.Inbound) error {
	if message.ID == "" || message.Peer == "" || len(message.Peer) > 256 {
		return nil
	}
	const platform = channelbinding.PlatformTelegram
	code := inboundPairingCode(message)
	if code != "" {
		canPair := !message.Group || message.PairingCommand
		recognized, acknowledgement, err := s.claimPairing(ctx, s.telegram.id, message.Peer, code, canPair)
		if err != nil {
			return err
		}
		if acknowledgement != "" && message.Respond != nil {
			answer, cancel := context.WithTimeout(ctx, s.blobs.Limits().HTTPTimeout)
			err := message.Respond(answer, acknowledgement)
			cancel()
			if err != nil && ctx.Err() == nil {
				s.log.WarnContext(ctx, "channel pairing acknowledgement failed", "platform", platform, "error_type", fmt.Sprintf("%T", err))
			}
		}
		if recognized {
			return nil
		}
	}
	if message.PairingCommand || message.Group && !message.Directed {
		return nil
	}
	row, err := s.database.ChannelBinding.Query().Where(channelbinding.PlatformEQ(platform), channelbinding.BotIDEQ(s.telegram.id),
		channelbinding.PeerEQ(message.Peer), channelbinding.EnabledEQ(true), channelbinding.HasAccountWith(account.DisabledEQ(false))).Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	err = s.inbound(ctx, bindingValue(row), message)
	if err != nil {
		if reason := channelInputRejection(err); reason != "" {
			s.log.WarnContext(ctx, "channel input rejected", "binding_id", row.ID, "platform", platform, "reason", reason)
			return nil
		}
	}
	return err
}

func channelInputRejection(err error) string {
	if ent.IsNotFound(err) {
		return "channel route or account no longer available"
	}
	for _, reason := range []error{host.ErrInvalid, host.ErrLocked, host.ErrArchived, host.ErrBusy, host.ErrConfirmation,
		host.ErrPersonalAgent, blob.ErrQuota, relay.ErrModel} {
		if errors.Is(err, reason) {
			return reason.Error()
		}
	}
	return ""
}
