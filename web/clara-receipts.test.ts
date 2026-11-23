import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { findClaraReply } from './src/clara-receipts'
import { ChatMessageSchema } from './src/rpc/clara/v1/conversations_pb'

test('回复回执按发送批次匹配，同时支持引用一张独立附件', () => {
  const message = create(ChatMessageSchema, {id: 'input', sendKey: 'input', role: 'user', channelId: 'web', turnId: 'turn', sequence: 1n})
  const file = create(ChatMessageSchema, {id: 'image', sendKey: 'input', role: 'user', channelId: 'web', turnId: 'turn', sequence: 2n,
    attachment: {name: '图片.png', path: '/image.png'}})
  const other = create(ChatMessageSchema, {id: 'other', sendKey: 'other', role: 'assistant', channelId: 'web', turnId: 'turn',
    sequence: 3n, replyTo: 'another-input'})
  const child = create(ChatMessageSchema, {id: 'child', sendKey: 'other', role: 'assistant', channelId: 'web', turnId: 'turn',
    sequence: 4n, attachment: {name: '文件.txt', path: '/file.txt'}})
  expect(findClaraReply(message, [message, file, other, child])).toBeUndefined()

  const reply = create(ChatMessageSchema, {id: 'reply', sendKey: 'reply', role: 'assistant', channelId: 'web', turnId: 'later',
    sequence: 5n, replyTo: file.id, attachment: {name: '回复.png', path: '/reply.png'}})
  expect(findClaraReply(message, [message, file, other, child, reply])).toBe(reply)
})
