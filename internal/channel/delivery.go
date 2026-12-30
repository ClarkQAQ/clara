package channel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/channelbinding"
	"clara/ent/cloud/channeldelivery"
	"clara/ent/cloud/channelinput"
	"clara/ent/cloud/message"
	"clara/ent/cloud/run"
	"clara/ent/cloud/turninput"
	"clara/internal/agent/host"
	"clara/internal/apperror"
	"clara/internal/billing"
	"clara/internal/channel/wire"
	store "clara/internal/store/cloud"
)

func setDeliveryState(ctx context.Context, tx *ent.Tx, row *ent.ChannelDelivery, state string) (bool, error) {
	update := tx.ChannelDelivery.Update().Where(channeldelivery.IDEQ(row.ID), channeldelivery.StateEQ(row.State),
		channeldelivery.InterruptionEQ(row.Interruption)).SetState(state)
	if state == "interrupted" {
		update.AddInterruption(1)
	}
	count, err := update.Save(ctx)
	if err != nil || count == 0 {
		return false, err
	}
	if row.MessageID != "" {
		_, err = tx.Message.Update().Where(message.Or(message.KeyEQ(row.MessageID), message.SendKeyEQ(row.MessageID))).SetDeliveryState(state).Save(ctx)
	}
	return true, err
}

func (s *Service) cancelDeliveries(ctx context.Context, tx *ent.Tx, bindingID string) error {
	rows, err := tx.ChannelDelivery.Query().Where(channeldelivery.BindingIDEQ(bindingID), channeldelivery.StateIn("pending", "interrupted")).
		Order(channeldelivery.BySequence()).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		updated, err := setDeliveryState(ctx, tx, row, "canceled")
		if err != nil {
			return err
		}
		if !updated || row.MessageID == "" {
			continue
		}
		owner, err := deliveryConversation(ctx, tx.Client(), row)
		if ent.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := s.database.AppendTimeline(ctx, tx, store.TimelineEvent{ConversationID: owner, TurnID: row.TurnID,
			Kind: "message", Body: row.MessageID, CreatedAt: time.Now().UnixMilli()}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) markDeliveryProgress(ctx context.Context, id string, progress int, actual json.RawMessage) error {
	update := s.database.ChannelDelivery.Update().Where(channeldelivery.IDEQ(id), channeldelivery.StateEQ("sending")).SetProgress(int64(progress))
	if actual != nil {
		update.SetFiles(actual)
	}
	return update.Exec(ctx)
}

// AwaitDelivery waits briefly for the delivery of a reply to a channel input in this turn.
func (s *Service) AwaitDelivery(ctx context.Context, conversation, turn, deliveryID string) string {
	ctx, cancel := context.WithTimeout(store.WithoutDebugLogging(ctx), s.blobs.Limits().ChannelReceiptTimeout)
	defer cancel()
	owned, err := s.database.Run.Query().Where(run.IDEQ(turn), run.ConversationIDEQ(conversation)).Exist(ctx)
	if err != nil || !owned {
		return ""
	}
	changes, unwatch := s.database.WatchTimeline(conversation)
	defer unwatch()
	query := s.database.ChannelDelivery.Query().Where(channeldelivery.IDEQ(deliveryID), channeldelivery.TurnIDEQ(turn))
	delivery, err := query.Clone().Only(ctx)
	if err != nil {
		return ""
	}
	status := delivery.State
	if status != "pending" && status != "sending" {
		return status
	}
	triggered, err := s.database.ChannelInput.Query().Where(channelinput.BindingIDEQ(delivery.BindingID),
		channelinput.HasMessageWith(message.ConversationIDEQ(conversation),
			message.HasTurnInputsWith(turninput.TurnIDEQ(turn), turninput.DeliveredEQ(true)))).Exist(ctx)
	if err != nil || !triggered {
		return status
	}
	// The poll also observes route invalidation and deliveries made without a local wake.
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	for status == "pending" || status == "sending" {
		if status == "pending" {
			blocked, err := s.database.ChannelDelivery.Query().Where(channeldelivery.BindingIDEQ(delivery.BindingID),
				channeldelivery.SequenceLT(delivery.Sequence), channeldelivery.StateEQ("interrupted")).Exist(ctx)
			if err != nil || blocked {
				return status
			}
		}
		select {
		case <-ctx.Done():
			return status
		case <-changes:
		case <-poll.C:
		}
		next, err := query.Clone().Select(channeldelivery.FieldState).String(ctx)
		if ent.IsNotFound(err) {
			return ""
		}
		if err != nil {
			return status
		}
		if status == "sending" && next == "pending" {
			// The adapter could not start sending. The worker will retry this reply.
			return next
		}
		status = next
	}
	return status
}

func deliveryConversation(ctx context.Context, tx *ent.Client, row *ent.ChannelDelivery) (string, error) {
	if row.TurnID != "" {
		return tx.Run.Query().Where(run.IDEQ(row.TurnID)).Select(run.FieldConversationID).String(ctx)
	}
	return tx.Message.Query().Where(message.KeyEQ(row.MessageID), message.TurnIDEQ(""),
		message.ChannelIDEQ(row.BindingID), message.RoleEQ("assistant")).Select(message.FieldConversationID).String(ctx)
}

func (s *Service) claimDelivery(ctx context.Context, binding Binding) (delivery *ent.ChannelDelivery, conversationID string, timeout time.Duration, err error) {
	pollCtx := store.WithoutDebugLogging(ctx)
	err = s.database.Write(pollCtx, func(tx *ent.Tx) error {
		// An interrupted or in-flight head blocks later deliveries of this binding.
		row, err := tx.ChannelDelivery.Query().Where(channeldelivery.BindingIDEQ(binding.ID), channeldelivery.StateIn("pending", "sending", "interrupted")).
			Order(channeldelivery.BySequence()).First(pollCtx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.State != "pending" || !bytes.Equal(row.Credential, binding.Credential) {
			return nil
		}
		owner, err := deliveryConversation(pollCtx, tx.Client(), row)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		chat, err := s.database.LockConversation(ctx, tx, owner)
		if ent.IsNotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if chat.AccountID != binding.Account {
			return nil
		}
		rights, err := billing.ResolveRights(ctx, tx.Client(), binding.Account, time.Now().UnixMilli())
		if err != nil || !rights.PersonalAgent {
			return err
		}
		route, err := s.bindingForUpdate(tx).Where(channelbinding.IDEQ(binding.ID), channelbinding.AccountIDEQ(binding.Account),
			channelbinding.EnabledEQ(true), channelbinding.CredentialEQ(binding.Credential)).Select(channelbinding.FieldTransferTimeoutNs).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		timeout = time.Duration(route.TransferTimeoutNs)
		currentOwner, err := deliveryConversation(pollCtx, tx.Client(), row)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil || currentOwner != owner {
			return err
		}
		claimed, err := setDeliveryState(ctx, tx, row, "sending")
		if err != nil || !claimed {
			return err
		}
		row.State = "sending"
		delivery, conversationID = row, owner
		if row.MessageID == "" {
			s.database.NotifyTimelineAfterCommit(tx, conversationID)
			return nil
		}
		_, err = s.database.AppendTimeline(ctx, tx, store.TimelineEvent{ConversationID: conversationID,
			TurnID: row.TurnID, Kind: "message", Body: row.MessageID, CreatedAt: time.Now().UnixMilli()})
		return err
	})
	return delivery, conversationID, timeout, err
}

func (s *Service) deliver(ctx context.Context, binding Binding, adapter wire.Sender) (bool, error) {
	delivery, conversationID, timeout, err := s.claimDelivery(ctx, binding)
	if err != nil || delivery == nil {
		return false, err
	}
	binding.TransferTimeout = timeout
	started := time.Now()
	send, cancel := context.WithTimeout(ctx, s.blobs.Limits().HTTPTimeout)
	options, err := s.deliveryOptions(send, binding, adapter, delivery, conversationID)
	cancel()
	if err == nil {
		err = s.sendOutput(ctx, binding, adapter, delivery.ID, options, delivery.Body, delivery.Files, int(delivery.Progress))
	}
	status := "delivered"
	switch {
	case errors.Is(err, wire.ErrUnavailable):
		status = "pending"
	case errors.Is(err, wire.ErrQuoteUnavailable):
		status = wire.DeliveryQuoteUnavailable
	case errors.Is(err, wire.ErrAttachmentUnavailable):
		status = wire.DeliveryAttachmentUnavailable
	case err != nil:
		status = "interrupted"
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.blobs.Limits().PersistTimeout)
	defer cancel()
	now := time.Now().UnixMilli()
	events := []store.TimelineEvent{{ConversationID: conversationID, TurnID: delivery.TurnID, Kind: "message", Body: delivery.MessageID, CreatedAt: now}}
	if status == "interrupted" {
		events = append(events, store.TimelineEvent{ConversationID: conversationID, TurnID: delivery.TurnID,
			Kind: "channel.interrupted", Body: delivery.ID, CreatedAt: now})
	}
	saved, saveErr := s.saveDelivery(persist, delivery, conversationID, status, events...)
	if saveErr != nil {
		return false, errors.Join(err, saveErr)
	}
	s.log.DebugContext(persist, "channel delivery finished", "binding_id", binding.ID, "platform", binding.Platform,
		"run_id", delivery.TurnID, "status", saved, "duration", time.Since(started))
	if saved == "pending" {
		return false, nil
	}
	if saved == wire.DeliveryQuoteUnavailable || saved == wire.DeliveryAttachmentUnavailable {
		return true, nil
	}
	return saved != "interrupted", err
}

func (s *Service) openDeliveryKey(binding, key string) (string, error) {
	if key == "" {
		return "", nil
	}
	raw, err := base64.RawStdEncoding.DecodeString(key)
	if err != nil {
		return "", err
	}
	return s.open(binding, raw)
}

func (s *Service) deliveryOptions(ctx context.Context, binding Binding, adapter wire.Sender, delivery *ent.ChannelDelivery, conversationID string) (wire.SendOptions, error) {
	var options wire.SendOptions
	value, err := s.openDeliveryKey(binding.ID, delivery.ReplyKey)
	if err != nil {
		return options, err
	}
	if binding.Platform == string(channelbinding.PlatformWechat) {
		options.ContextToken = value
		if delivery.Metadata != nil {
			options.QuoteMessageID = delivery.Metadata.QuoteMessageID
		}
		return options, nil
	}
	options.ReplyKey = value
	var topicSource string
	if delivery.Metadata != nil {
		options.TopicID = delivery.Metadata.TopicID
		if delivery.Metadata.TopicSourceKey != "" {
			if delivery.Metadata.TopicSourceKey == delivery.ReplyKey {
				topicSource = value
			} else {
				topicSource, err = s.openDeliveryKey(binding.ID, delivery.Metadata.TopicSourceKey)
				if err != nil {
					return options, err
				}
			}
		}
	} else if value != "" {
		// Legacy rows stored a reply key even when the agent omitted reply_to.
		explicit, err := s.database.Message.Query().Where(message.ConversationIDEQ(conversationID),
			message.TurnIDEQ(delivery.TurnID), message.KeyEQ(delivery.MessageID), message.ReplyToNEQ("")).Exist(ctx)
		if err != nil {
			return options, err
		}
		topicSource = value
		if !explicit {
			options.ReplyKey = ""
		}
	}
	if resolver, ok := adapter.(wire.TopicResolver); ok && topicSource != "" {
		options.TopicID, err = resolver.ResolveTopic(ctx, topicSource)
	}
	return options, err
}

func (s *Service) saveDelivery(ctx context.Context, delivery *ent.ChannelDelivery, conversationID, status string, events ...store.TimelineEvent) (string, error) {
	err := s.database.Write(ctx, func(tx *ent.Tx) error {
		if conversationID != "" {
			if _, err := s.database.LockConversation(ctx, tx, conversationID); ent.IsNotFound(err) {
				events = nil
			} else if err != nil {
				return err
			}
		}
		binding, err := s.bindingForUpdate(tx).Where(channelbinding.IDEQ(delivery.BindingID)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		// A failed send on a replaced route must not block the current route.
		if status != "delivered" && (binding == nil || !bytes.Equal(binding.Credential, delivery.Credential)) {
			status = "canceled"
		}
		updated, err := setDeliveryState(ctx, tx, delivery, status)
		if err != nil || !updated {
			return err
		}
		for _, event := range events {
			if _, err := s.database.AppendTimeline(ctx, tx, event); err != nil {
				return err
			}
		}
		return nil
	})
	return status, err
}

func (s *Service) recoverDeliveries(ctx context.Context) error {
	rows, err := s.database.ChannelDelivery.Query().Where(channeldelivery.StateEQ("sending")).
		Order(channeldelivery.ByBindingID(), channeldelivery.BySequence()).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		conversationID, err := deliveryConversation(ctx, s.database.Client, row)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		var events []store.TimelineEvent
		if conversationID != "" {
			events = append(events, store.TimelineEvent{ConversationID: conversationID, TurnID: row.TurnID, Kind: "channel.interrupted",
				Body: "The external delivery outcome is unknown. Check the channel status.", CreatedAt: time.Now().UnixMilli()})
		}
		if _, err := s.saveDelivery(ctx, row, conversationID, "interrupted", events...); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Retry(ctx context.Context, account, conversation, turn string, messages ...string) error {
	target := ""
	if len(messages) > 0 {
		target = messages[0]
	}
	return s.resolveDelivery(ctx, account, conversation, turn, target, "", 0, false)
}

// ResolveDelivery applies an action only to the displayed interruption.
func (s *Service) ResolveDelivery(ctx context.Context, account, conversation, turn, target, batch string, revision int64, confirm bool) error {
	if target == "" || batch == "" || revision < 0 {
		return host.ErrInvalid
	}
	return s.resolveDelivery(ctx, account, conversation, turn, target, batch, revision, confirm)
}

func (s *Service) resolveDelivery(ctx context.Context, account, conversation, turn, target, batch string, revision int64, confirm bool) error {
	state, eventKind := "pending", "channel.retry"
	if confirm {
		state, eventKind = "confirmed", "channel.confirmed"
	}
	return s.database.Write(ctx, func(tx *ent.Tx) error {
		value, err := s.database.LockConversation(ctx, tx, conversation)
		if err != nil {
			return err
		}
		if value.AccountID != account {
			return &ent.NotFoundError{}
		}
		if value.Locked {
			return host.ErrLocked
		}
		if err := host.RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
			return err
		}
		if turn != "" {
			if _, err := tx.Run.Query().Where(run.IDEQ(turn), run.ConversationIDEQ(conversation)).OnlyID(ctx); err != nil {
				return err
			}
		} else if target == "" {
			return &ent.NotFoundError{}
		}
		query := tx.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(turn), channeldelivery.StateEQ("interrupted"))
		if batch != "" {
			query.Where(channeldelivery.IDEQ(batch), channeldelivery.InterruptionEQ(revision))
		}
		deliveryTarget := target
		if target != "" {
			row, err := tx.Message.Query().Where(message.KeyEQ(target), message.ConversationIDEQ(conversation), message.TurnIDEQ(turn)).
				Select(message.FieldSendKey).Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
			}
			if row == nil && (turn == "" || batch != "") {
				return &ent.NotFoundError{}
			}
			if row != nil && row.SendKey != "" {
				deliveryTarget = row.SendKey
			}
			query.Where(channeldelivery.MessageIDEQ(deliveryTarget))
		}
		rows, err := query.All(ctx)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return &ent.NotFoundError{}
		}
		bindingIDs := make([]string, 0, len(rows))
		for _, row := range rows {
			bindingIDs = append(bindingIDs, row.BindingID)
		}
		bindings, err := s.bindingForUpdate(tx).Where(channelbinding.IDIn(bindingIDs...), channelbinding.AccountIDEQ(account)).
			Order(channelbinding.ByID()).All(ctx)
		if err != nil {
			return err
		}
		routes := make(map[string]*ent.ChannelBinding, len(bindings))
		for _, binding := range bindings {
			routes[binding.ID] = binding
		}
		resolved := false
		for _, row := range rows {
			route := routes[row.BindingID]
			if route == nil || !bytes.Equal(route.Credential, row.Credential) {
				continue
			}
			if !confirm && !route.Enabled {
				if batch != "" {
					return apperror.Wrap(host.ErrInvalid, "delivery_channel_disabled", "Enable this channel before resending", nil)
				}
				continue
			}
			updated, err := setDeliveryState(ctx, tx, row, state)
			if err != nil {
				return err
			}
			if updated {
				resolved = true
				s.database.NotifyChannelOutboxAfterCommit(tx, row.BindingID)
			}
		}
		if !resolved {
			return &ent.NotFoundError{}
		}
		now := time.Now().UnixMilli()
		if _, err := s.database.AppendTimeline(ctx, tx, store.TimelineEvent{ConversationID: conversation, TurnID: turn,
			Kind: "message", Body: deliveryTarget, CreatedAt: now}); err != nil {
			return err
		}
		_, err = s.database.AppendTimeline(ctx, tx, store.TimelineEvent{ConversationID: conversation, TurnID: turn, Kind: eventKind, Body: batch, CreatedAt: now})
		return err
	})
}
