-- name: ListChannelBindings :many
SELECT id, platform, peer, enabled FROM channel_bindings
WHERE account_id = ? ORDER BY platform, id;

-- name: SetChannelBindingEnabled :execrows
UPDATE channel_bindings SET enabled = ? WHERE account_id = ? AND id = ?;

-- name: PutChannelBinding :execrows
INSERT INTO channel_bindings(id, account_id, platform, peer, credential, credential_hash, enabled)
VALUES(?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET platform = excluded.platform, peer = excluded.peer,
  credential = excluded.credential, credential_hash = excluded.credential_hash,
  enabled = excluded.enabled, cursor = '' WHERE account_id = excluded.account_id;

-- name: CancelChannelMessages :exec
UPDATE messages SET delivery_state = 'canceled' WHERE id IN (
  SELECT o.message_id FROM channel_outbox o JOIN channel_bindings c ON c.id = o.binding_id
  WHERE c.id = sqlc.arg(binding_id) AND c.account_id = sqlc.arg(account_id)
    AND o.state IN ('pending', 'interrupted')
);

-- name: ClearChannelInputs :exec
DELETE FROM channel_inputs WHERE binding_id = ?;

-- name: CancelChannelOutbox :exec
UPDATE channel_outbox SET state = 'canceled'
WHERE binding_id = sqlc.arg(binding_id) AND state IN ('pending', 'interrupted')
  AND EXISTS (SELECT 1 FROM channel_bindings WHERE id = sqlc.arg(binding_id) AND account_id = sqlc.arg(account_id));

-- name: DeleteChannelBinding :exec
DELETE FROM channel_bindings WHERE id = ? AND account_id = ?;

-- name: InsertChannelRecoveryEvents :exec
INSERT INTO events(conversation_id, turn_id, kind, body, created_at)
SELECT t.conversation_id, o.turn_id, 'channel.interrupted', CAST(sqlc.arg(body) AS TEXT), CAST(sqlc.arg(created_at) AS INTEGER)
FROM channel_outbox o JOIN runs t ON t.id = o.turn_id WHERE o.state = 'sending';

-- name: InterruptSendingChannelMessages :exec
UPDATE messages SET delivery_state = 'interrupted' WHERE id IN (
  SELECT message_id FROM channel_outbox WHERE state = 'sending'
);

-- name: InterruptSendingChannelOutbox :exec
UPDATE channel_outbox SET state = 'interrupted' WHERE state = 'sending';

-- name: ListEnabledChannelBindings :many
SELECT id, account_id, platform, peer, credential, cursor FROM channel_bindings WHERE enabled = 1;

-- name: UpdateChannelCursor :exec
UPDATE channel_bindings SET cursor = ? WHERE id = ? AND enabled = 1 AND credential = ?;

-- name: NextChannelDelivery :one
SELECT o.id, o.message_id, o.turn_id, o.body, o.reply_key, t.conversation_id, o.files, o.progress
FROM channel_outbox o JOIN channel_bindings c ON c.id = o.binding_id JOIN runs t ON t.id = o.turn_id
WHERE o.binding_id = sqlc.arg(binding_id) AND c.enabled = 1 AND c.credential = sqlc.arg(credential)
  AND o.credential = c.credential AND o.state = 'pending'
  AND NOT EXISTS (
    SELECT 1 FROM channel_outbox earlier
    WHERE earlier.binding_id = o.binding_id AND earlier.rowid < o.rowid
      AND earlier.state IN ('pending', 'sending', 'interrupted')
  )
ORDER BY o.rowid LIMIT 1;

-- name: SetChannelMessageDeliveryState :exec
UPDATE messages SET delivery_state = ? WHERE id = ?;

-- name: SetChannelOutboxState :exec
UPDATE channel_outbox SET state = ? WHERE id = ?;

-- name: RetryChannelOutbox :execrows
UPDATE channel_outbox SET state = 'pending'
WHERE turn_id = sqlc.arg(turn_id) AND state = 'interrupted'
  AND (CAST(sqlc.arg(message_id) AS TEXT) = '' OR message_id = sqlc.arg(message_id))
  AND EXISTS (
    SELECT 1 FROM channel_bindings c WHERE c.id = channel_outbox.binding_id AND c.account_id = sqlc.arg(account_id)
      AND c.enabled = 1 AND c.credential = channel_outbox.credential
  )
  AND EXISTS (SELECT 1 FROM runs WHERE id = sqlc.arg(turn_id) AND conversation_id = sqlc.arg(conversation_id));

-- name: MarkRetriedChannelMessagesPending :exec
UPDATE messages SET delivery_state = 'pending' WHERE id IN (
  SELECT o.message_id FROM channel_outbox o WHERE o.turn_id = sqlc.arg(turn_id) AND o.state = 'pending'
    AND (CAST(sqlc.arg(message_id) AS TEXT) = '' OR o.message_id = sqlc.arg(message_id))
);

-- name: UpdateChannelDeliveryProgress :exec
UPDATE channel_outbox SET progress = ? WHERE id = ? AND state = 'sending';
