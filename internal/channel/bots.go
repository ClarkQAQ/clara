package channel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/account"
	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/channelbotstate"
	"clara-cloud/ent/channeldelivery"
	"clara-cloud/ent/channelpairing"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/channel/telegram"
	"clara-cloud/internal/channel/wecom"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/relay"
)

type botRuntime struct {
	id      string
	adapter wire.SharedAdapter
}

var botPlatforms = [...]channelbinding.Platform{channelbinding.PlatformTelegram, channelbinding.PlatformWecom}

func configuredBots(cfg config.Env) map[channelbinding.Platform]botRuntime {
	bots := make(map[channelbinding.Platform]botRuntime, 2)
	if token := strings.TrimSpace(cfg.TelegramBotToken); token != "" {
		botID, _, _ := strings.Cut(token, ":")
		bots[channelbinding.PlatformTelegram] = botRuntime{id: botID, adapter: telegram.New(cfg.TelegramAPIBase, token, "")}
	}
	if botID, secret := strings.TrimSpace(cfg.WeComBotID), strings.TrimSpace(cfg.WeComSecret); botID != "" && secret != "" {
		bots[channelbinding.PlatformWecom] = botRuntime{id: botID, adapter: wecom.New(cfg.WeComSocketURL, botID, secret, "")}
	}
	return bots
}

type BotPlatform struct {
	Platform string
	Username string
}

func (s *Service) BotPlatforms() []BotPlatform {
	var platforms []BotPlatform
	for _, platform := range botPlatforms {
		bot, ok := s.bots[platform]
		if !ok {
			continue
		}
		entry := BotPlatform{Platform: string(platform)}
		if provider, ok := bot.adapter.(interface{ Username() string }); ok {
			entry.Username = provider.Username()
		}
		platforms = append(platforms, entry)
	}
	return platforms
}

// Prepare retires routes whose Bot credentials were managed by an account or whose Bot has been replaced.
func (s *Service) Prepare(ctx context.Context) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	return s.database.Write(ctx, func(tx *ent.Tx) error {
		if err := s.database.LockInstallation(ctx, tx); err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		for _, platform := range botPlatforms {
			stale := tx.ChannelPairing.Update().Where(channelpairing.PlatformEQ(string(platform)),
				channelpairing.UsedAtEQ(0), channelpairing.ExpiresAtGT(now))
			if bot, configured := s.bots[platform]; configured {
				stale.Where(channelpairing.BotIDNEQ(bot.id))
			}
			if _, err := stale.SetExpiresAt(now).Save(ctx); err != nil {
				return err
			}
		}
		rows, err := tx.ChannelBinding.Query().Where(
			channelbinding.PlatformIn(channelbinding.PlatformTelegram, channelbinding.PlatformWecom),
			channelbinding.Not(channelbinding.CredentialHashHasPrefix("retired:")),
		).Select(channelbinding.FieldID, channelbinding.FieldPlatform, channelbinding.FieldBotID, channelbinding.FieldEnabled).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			bot, configured := s.bots[row.Platform]
			switch {
			case row.BotID == "" || configured && row.BotID != bot.id:
				if err := s.retireBotBinding(ctx, tx, row.ID); err != nil {
					return err
				}
			case !configured && row.Enabled:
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

func (s *Service) runBot(ctx context.Context, platform channelbinding.Platform, bot botRuntime) {
	defer bot.adapter.Close()
	logger := s.log.With("platform", platform)
	pollCtx := entstore.WithoutDebugLogging(ctx)
	stateID := string(platform) + ":" + bot.id
	var cursor string
	for platform == channelbinding.PlatformTelegram && ctx.Err() == nil {
		state, err := s.database.ChannelBotState.Get(pollCtx, stateID)
		if err == nil {
			cursor = state.Cursor
			break
		}
		if ent.IsNotFound(err) {
			break
		}
		if ctx.Err() == nil {
			logger.WarnContext(ctx, "channel cursor load failed", "error_type", fmt.Sprintf("%T", err))
			waitBeforeReceive(ctx)
		}
	}
	s.receive(ctx, logger, cursor, bot.adapter.Receive, func(message wire.Inbound) error {
		return s.botInbound(ctx, platform, bot, message)
	}, func(next string) error {
		return s.database.ChannelBotState.Create().SetID(stateID).SetCursor(next).
			OnConflictColumns(channelbotstate.FieldID).UpdateCursor().Exec(pollCtx)
	})
}

func (s *Service) botInbound(ctx context.Context, platform channelbinding.Platform, bot botRuntime, message wire.Inbound) error {
	if message.ID == "" || message.Peer == "" || len(message.Peer) > 256 {
		return nil
	}
	code := inboundPairingCode(platform, message)
	if code != "" {
		canPair := !message.Group || platform == channelbinding.PlatformTelegram && message.PairingCommand ||
			platform == channelbinding.PlatformWecom && message.Directed
		recognized, personalAgentName, err := s.claimPairing(ctx, platform, bot.id, message.Peer, code, canPair)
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
	if message.PairingCommand || platform == channelbinding.PlatformTelegram && message.Group && !message.Directed {
		return nil
	}
	row, err := s.database.ChannelBinding.Query().Where(channelbinding.PlatformEQ(platform), channelbinding.BotIDEQ(bot.id),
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
