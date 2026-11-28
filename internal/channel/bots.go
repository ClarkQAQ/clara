package channel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/account"
	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/channeldelivery"
	"clara-cloud/ent/channelpairing"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/channel/telegram"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/relay"
	"clara-cloud/internal/secret"
)

type telegramBot struct {
	id      string
	adapter wire.SharedAdapter
	state   *telegram.State
}

func configureTelegram(cfg config.Env, database *entstore.Store, key *secret.Box, log *slog.Logger) telegramBot {
	token := strings.TrimSpace(cfg.TelegramBotToken)
	prefix, _, _ := strings.Cut(token, ":")
	botID, _ := strconv.ParseInt(prefix, 10, 64)
	options := telegram.Options{APIID: cfg.TelegramAPIID, APIHash: strings.TrimSpace(cfg.TelegramAPIHash), BotToken: token, BotID: botID}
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

// Prepare reconciles Telegram credentials and retires legacy bot routes before workers start.
func (s *Service) Prepare(ctx context.Context) error {
	ctx = entstore.WithoutDebugLogging(ctx)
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
		_, err := tx.ChannelPairing.Update().Where(channelpairing.UsedAtEQ(0), channelpairing.ExpiresAtGT(now),
			channelpairing.Or(staleTelegram, channelpairing.PlatformEQ(string(channelbinding.PlatformWecom)))).SetExpiresAt(now).Save(ctx)
		if err != nil {
			return err
		}
		rows, err := tx.ChannelBinding.Query().Where(
			channelbinding.PlatformIn(channelbinding.PlatformTelegram, channelbinding.PlatformWecom),
			channelbinding.Not(channelbinding.CredentialHashHasPrefix("retired:")),
		).Select(channelbinding.FieldID, channelbinding.FieldPlatform, channelbinding.FieldBotID, channelbinding.FieldEnabled).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			switch {
			case row.Platform == channelbinding.PlatformWecom || row.BotID == "" || botID != "" && row.BotID != botID:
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
		recognized, personalAgentName, err := s.claimPairing(ctx, s.telegram.id, message.Peer, code, canPair)
		if err != nil {
			return err
		}
		if personalAgentName != "" && message.Respond != nil {
			answer, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := message.Respond(answer, "Linked this chat to "+personalAgentName+".")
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
	for _, reason := range []error{agent.ErrInvalid, agent.ErrLocked, agent.ErrArchived, agent.ErrBusy, agent.ErrConfirmation,
		agent.ErrTokenQuota, blob.ErrQuota, relay.ErrModel} {
		if errors.Is(err, reason) {
			return reason.Error()
		}
	}
	return ""
}
