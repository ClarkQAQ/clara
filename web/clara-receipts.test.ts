import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { findClaraReply } from './src/clara-receipts'
import { ChatMessageSchema } from './src/rpc/cloud/v1/conversations_pb'

test('reply receipts match a send batch and can quote an independent attachment', () => {
  const message = create(ChatMessageSchema, {id: 'input', sendKey: 'input', role: 'user', channelId: 'web', turnId: 'turn', sequence: 1n})
  const file = create(ChatMessageSchema, {id: 'image', sendKey: 'input', role: 'user', channelId: 'web', turnId: 'turn', sequence: 2n,
    attachment: {name: 'image.png', path: '/image.png'}})
  const other = create(ChatMessageSchema, {id: 'other', sendKey: 'other', role: 'assistant', channelId: 'web', turnId: 'turn',
    sequence: 3n, replyTo: 'another-input'})
  const child = create(ChatMessageSchema, {id: 'child', sendKey: 'other', role: 'assistant', channelId: 'web', turnId: 'turn',
    sequence: 4n, attachment: {name: 'file.txt', path: '/file.txt'}})
  expect(findClaraReply(message, [message, file, other, child])).toBeUndefined()

  const reply = create(ChatMessageSchema, {id: 'reply', sendKey: 'reply', role: 'assistant', channelId: 'web', turnId: 'later',
    sequence: 5n, replyTo: file.id, attachment: {name: 'reply.png', path: '/reply.png'}})
  expect(findClaraReply(message, [message, file, other, child, reply])).toBe(reply)
})
