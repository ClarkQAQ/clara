-- name: RecallMessageByID :one
SELECT m.* FROM messages m JOIN conversation_memory_scope c ON c.id = m.conversation_id
WHERE m.id = sqlc.arg(message_id) AND c.account_id = sqlc.arg(account_id)
  AND c.memory_scope = CAST(sqlc.arg(memory_scope) AS TEXT)
  AND (CAST(sqlc.arg(owner_id) AS TEXT) = '' OR m.conversation_id = sqlc.arg(owner_id))
  AND m.role IN ('user', 'assistant', 'clara', 'channel', 'attachment')
  AND (CAST(sqlc.arg(channel_id) AS TEXT) = '' OR m.channel_id = sqlc.arg(channel_id))
  AND (CAST(sqlc.arg(keyword) AS TEXT) = '' OR instr(lower(m.body || ' ' || m.attachments), lower(sqlc.arg(keyword))) > 0)
  AND m.sequence <= CASE WHEN CAST(sqlc.arg(before_seq) AS INTEGER) = 0 THEN 9223372036854775807 ELSE sqlc.arg(before_seq) - 1 END
  AND (CAST(sqlc.arg(after_seq) AS INTEGER) = 0 OR m.sequence > sqlc.arg(after_seq));

-- name: RecallMessagesBefore :many
SELECT m.* FROM messages m
WHERE m.conversation_id IN (
  SELECT c.id FROM conversation_memory_scope c WHERE c.account_id = sqlc.arg(account_id)
    AND c.memory_scope = CAST(sqlc.arg(memory_scope) AS TEXT)
)
  AND m.role IN ('user', 'assistant', 'clara', 'channel', 'attachment')
  AND (CAST(sqlc.arg(channel_id) AS TEXT) = '' OR m.channel_id = sqlc.arg(channel_id))
  AND (CAST(sqlc.arg(keyword) AS TEXT) = '' OR instr(lower(m.body || ' ' || m.attachments), lower(sqlc.arg(keyword))) > 0)
  AND m.sequence <= CASE WHEN CAST(sqlc.arg(before_seq) AS INTEGER) = 0 THEN 9223372036854775807 ELSE sqlc.arg(before_seq) - 1 END
ORDER BY m.sequence DESC LIMIT sqlc.arg(page_size);

-- name: RecallMessagesAfter :many
SELECT m.* FROM messages m
WHERE m.conversation_id IN (
  SELECT c.id FROM conversation_memory_scope c WHERE c.account_id = sqlc.arg(account_id)
    AND c.memory_scope = CAST(sqlc.arg(memory_scope) AS TEXT)
)
  AND m.role IN ('user', 'assistant', 'clara', 'channel', 'attachment')
  AND (CAST(sqlc.arg(channel_id) AS TEXT) = '' OR m.channel_id = sqlc.arg(channel_id))
  AND (CAST(sqlc.arg(keyword) AS TEXT) = '' OR instr(lower(m.body || ' ' || m.attachments), lower(sqlc.arg(keyword))) > 0)
  AND m.sequence > CAST(sqlc.arg(after_seq) AS INTEGER)
ORDER BY m.sequence ASC LIMIT sqlc.arg(page_size);

-- name: RecallMessagesAround :many
WITH anchor AS (SELECT CAST(sqlc.arg(around_seq) AS INTEGER) AS sequence)
SELECT m.* FROM messages m
WHERE m.conversation_id IN (
  SELECT c.id FROM conversation_memory_scope c WHERE c.account_id = sqlc.arg(account_id)
    AND c.memory_scope = CAST(sqlc.arg(memory_scope) AS TEXT)
    AND (CAST(sqlc.arg(owner_id) AS TEXT) = '' OR c.id = sqlc.arg(owner_id))
)
  AND m.role IN ('user', 'assistant', 'clara', 'channel', 'attachment')
  AND (CAST(sqlc.arg(channel_id) AS TEXT) = '' OR m.channel_id = sqlc.arg(channel_id))
  AND (CAST(sqlc.arg(keyword) AS TEXT) = '' OR instr(lower(m.body || ' ' || m.attachments), lower(sqlc.arg(keyword))) > 0)
ORDER BY abs(m.sequence - (SELECT sequence FROM anchor)), m.sequence ASC LIMIT sqlc.arg(page_size);

-- name: RecallOwnerMessagesBefore :many
SELECT m.* FROM messages m JOIN conversation_memory_scope c ON c.id = m.conversation_id
WHERE m.conversation_id = sqlc.arg(owner_id) AND c.account_id = sqlc.arg(account_id)
  AND c.memory_scope = CAST(sqlc.arg(memory_scope) AS TEXT)
  AND m.role IN ('user', 'assistant', 'clara', 'channel', 'attachment')
  AND (CAST(sqlc.arg(keyword) AS TEXT) = '' OR instr(lower(m.body || ' ' || m.attachments), lower(sqlc.arg(keyword))) > 0)
  AND m.sequence <= CASE WHEN CAST(sqlc.arg(before_seq) AS INTEGER) = 0 THEN 9223372036854775807 ELSE sqlc.arg(before_seq) - 1 END
ORDER BY m.sequence DESC LIMIT sqlc.arg(page_size);

-- name: RecallOwnerChannelMessagesBefore :many
SELECT m.* FROM messages m JOIN conversation_memory_scope c ON c.id = m.conversation_id
WHERE m.conversation_id = sqlc.arg(owner_id) AND c.account_id = sqlc.arg(account_id)
  AND c.memory_scope = CAST(sqlc.arg(memory_scope) AS TEXT)
  AND m.channel_id = sqlc.arg(channel_id)
  AND m.role IN ('user', 'assistant', 'clara', 'channel', 'attachment')
  AND (CAST(sqlc.arg(keyword) AS TEXT) = '' OR instr(lower(m.body || ' ' || m.attachments), lower(sqlc.arg(keyword))) > 0)
  AND m.sequence <= CASE WHEN CAST(sqlc.arg(before_seq) AS INTEGER) = 0 THEN 9223372036854775807 ELSE sqlc.arg(before_seq) - 1 END
ORDER BY m.sequence DESC LIMIT sqlc.arg(page_size);

-- name: RecallOwnerMessagesAfter :many
SELECT m.* FROM messages m JOIN conversation_memory_scope c ON c.id = m.conversation_id
WHERE m.conversation_id = sqlc.arg(owner_id) AND c.account_id = sqlc.arg(account_id)
  AND c.memory_scope = CAST(sqlc.arg(memory_scope) AS TEXT)
  AND m.role IN ('user', 'assistant', 'clara', 'channel', 'attachment')
  AND (CAST(sqlc.arg(keyword) AS TEXT) = '' OR instr(lower(m.body || ' ' || m.attachments), lower(sqlc.arg(keyword))) > 0)
  AND m.sequence > CAST(sqlc.arg(after_seq) AS INTEGER)
ORDER BY m.sequence ASC LIMIT sqlc.arg(page_size);

-- name: RecallOwnerChannelMessagesAfter :many
SELECT m.* FROM messages m JOIN conversation_memory_scope c ON c.id = m.conversation_id
WHERE m.conversation_id = sqlc.arg(owner_id) AND c.account_id = sqlc.arg(account_id)
  AND c.memory_scope = CAST(sqlc.arg(memory_scope) AS TEXT)
  AND m.channel_id = sqlc.arg(channel_id)
  AND m.role IN ('user', 'assistant', 'clara', 'channel', 'attachment')
  AND (CAST(sqlc.arg(keyword) AS TEXT) = '' OR instr(lower(m.body || ' ' || m.attachments), lower(sqlc.arg(keyword))) > 0)
  AND m.sequence > CAST(sqlc.arg(after_seq) AS INTEGER)
ORDER BY m.sequence ASC LIMIT sqlc.arg(page_size);

-- name: ConversationMemoryScope :one
SELECT CAST(memory_scope AS TEXT) FROM conversation_memory_scope WHERE account_id = ? AND id = ?;

-- name: ListManagedConversations :many
SELECT c.* FROM conversations c JOIN conversation_memory_scope s ON s.id = c.id
WHERE c.account_id = ? AND c.kind = 'ordinary' AND s.memory_scope = ''
ORDER BY c.pinned DESC, c.updated_at DESC, c.id;
