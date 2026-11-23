package channel

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/channelbinding"
	"clara-cloud/ent/channeldelivery"
	"clara-cloud/ent/message"
	"clara-cloud/ent/run"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/channel/wire"
	"clara-cloud/internal/db/entstore"
)

func setDeliveryState(ctx context.Context, tx *ent.Tx, row *ent.ChannelDelivery, state string) (bool, error) {
	count, err := tx.ChannelDelivery.Update().Where(channeldelivery.IDEQ(row.ID), channeldelivery.StateEQ(row.State)).SetState(state).Save(ctx)
	if err != nil || count == 0 {
		return false, err
	}
	if row.MessageID != "" {
		_, err = tx.Message.Update().Where(message.Or(message.KeyEQ(row.MessageID), message.SendKeyEQ(row.MessageID))).SetDeliveryState(state).Save(ctx)
	}
	return true, err
}

func cancelDeliveries(ctx context.Context, tx *ent.Tx, bindingID string) error {
	rows, err := tx.ChannelDelivery.Query().Where(channeldelivery.BindingIDEQ(bindingID), channeldelivery.StateIn("pending", "interrupted")).
		Order(channeldelivery.BySequence()).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if _, err := setDeliveryState(ctx, tx, row, "canceled"); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) markDeliveryProgress(ctx context.Context, id string, progress int) error {
	_, err := s.database.ChannelDelivery.Update().Where(channeldelivery.IDEQ(id), channeldelivery.StateEQ("sending")).SetProgress(int64(progress)).Save(ctx)
	return err
}

func (s *Service) claimDelivery(ctx context.Context, binding Binding) (delivery *ent.ChannelDelivery, conversationID string, err error) {
	pollCtx := entstore.WithoutDebugLogging(ctx)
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
		turn, err := tx.Run.Get(ctx, row.TurnID)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := s.database.LockConversation(ctx, tx, turn.ConversationID); ent.IsNotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		_, err = s.bindingForUpdate(tx).Where(channelbinding.IDEQ(binding.ID), channelbinding.AccountIDEQ(binding.Account),
			channelbinding.EnabledEQ(true), channelbinding.CredentialEQ(binding.Credential)).OnlyID(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		stillExists, err := tx.Run.Query().Where(run.IDEQ(row.TurnID), run.ConversationIDEQ(turn.ConversationID)).Exist(ctx)
		if err != nil || !stillExists {
			return err
		}
		claimed, err := setDeliveryState(ctx, tx, row, "sending")
		if err == nil && claimed {
			row.State = "sending"
			delivery, conversationID = row, turn.ConversationID
		}
		return err
	})
	return delivery, conversationID, err
}

func (s *Service) deliver(ctx context.Context, binding Binding, adapter wire.Adapter) error {
	delivery, conversationID, err := s.claimDelivery(ctx, binding)
	if err != nil || delivery == nil {
		return err
	}
	started := time.Now()
	reply := delivery.ReplyKey
	raw, err := base64.RawStdEncoding.DecodeString(reply)
	if err == nil && reply != "" {
		reply, err = s.open(binding.ID, raw)
	}
	if err == nil {
		send, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = s.sendOutput(send, binding, adapter, delivery.ID, reply, delivery.Body, delivery.Files, int(delivery.Progress))
		cancel()
	}
	status := "delivered"
	if errors.Is(err, wire.ErrUnavailable) {
		status = "pending"
	} else if err != nil {
		status = "interrupted"
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	now := time.Now().UnixMilli()
	events := []entstore.TimelineEvent{{ConversationID: conversationID, TurnID: delivery.TurnID, Kind: "message", Body: delivery.MessageID, CreatedAt: now}}
	if status == "interrupted" {
		events = append(events, entstore.TimelineEvent{ConversationID: conversationID, TurnID: delivery.TurnID,
			Kind: "channel.interrupted", Body: delivery.ID, CreatedAt: now})
	}
	saved, saveErr := s.saveDelivery(persist, delivery, conversationID, status, events...)
	if saveErr != nil {
		return errors.Join(err, saveErr)
	}
	s.log.DebugContext(persist, "channel delivery finished", "binding_id", binding.ID, "platform", binding.Platform,
		"run_id", delivery.TurnID, "status", saved, "duration", time.Since(started))
	if status == "pending" {
		return nil
	}
	return err
}

func (s *Service) saveDelivery(ctx context.Context, delivery *ent.ChannelDelivery, conversationID, status string, events ...entstore.TimelineEvent) (string, error) {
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
		turn, err := s.database.Run.Get(ctx, row.TurnID)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		var conversationID string
		var events []entstore.TimelineEvent
		if turn != nil {
			conversationID = turn.ConversationID
			events = append(events, entstore.TimelineEvent{ConversationID: conversationID, TurnID: row.TurnID, Kind: "channel.interrupted",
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
	return s.database.Write(ctx, func(tx *ent.Tx) error {
		value, err := s.database.LockConversation(ctx, tx, conversation)
		if err != nil {
			return err
		}
		if value.AccountID != account {
			return &ent.NotFoundError{}
		}
		if value.Locked {
			return agent.ErrLocked
		}
		if _, err := tx.Run.Query().Where(run.IDEQ(turn), run.ConversationIDEQ(conversation)).OnlyID(ctx); err != nil {
			return err
		}
		query := tx.ChannelDelivery.Query().Where(channeldelivery.TurnIDEQ(turn), channeldelivery.StateEQ("interrupted"))
		deliveryTarget := target
		if target != "" {
			row, err := tx.Message.Query().Where(message.KeyEQ(target), message.ConversationIDEQ(conversation), message.TurnIDEQ(turn)).
				Select(message.FieldSendKey).Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return err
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
		bindings, err := s.bindingForUpdate(tx).Where(channelbinding.IDIn(bindingIDs...), channelbinding.AccountIDEQ(account), channelbinding.EnabledEQ(true)).
			Order(channelbinding.ByID()).All(ctx)
		if err != nil {
			return err
		}
		credentials := make(map[string][]byte, len(bindings))
		for _, binding := range bindings {
			credentials[binding.ID] = binding.Credential
		}
		retried := false
		for _, row := range rows {
			credential, ok := credentials[row.BindingID]
			if !ok || !bytes.Equal(credential, row.Credential) {
				continue
			}
			updated, err := setDeliveryState(ctx, tx, row, "pending")
			if err != nil {
				return err
			}
			retried = retried || updated
		}
		if !retried {
			return &ent.NotFoundError{}
		}
		now := time.Now().UnixMilli()
		if _, err := s.database.AppendTimeline(ctx, tx, entstore.TimelineEvent{ConversationID: conversation, TurnID: turn,
			Kind: "message", Body: deliveryTarget, CreatedAt: now}); err != nil {
			return err
		}
		_, err = s.database.AppendTimeline(ctx, tx, entstore.TimelineEvent{ConversationID: conversation, TurnID: turn, Kind: "channel.retry", CreatedAt: now})
		return err
	})
}
