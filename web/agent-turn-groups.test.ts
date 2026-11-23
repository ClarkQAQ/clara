import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { buildAgentTurnGroups, messageDisplayText } from './src/agent-turn-groups'
import { ChatMessageSchema } from './src/rpc/clara/v1/conversations_pb'

test('独立附件保留自己的消息标识并归属原轮次', () => {
  const input = create(ChatMessageSchema, {id:'request', sendKey:'request', role:'user', turnId:'turn', sequence:1n, text:'发给我'})
  const file = create(ChatMessageSchema, {id:'file', sendKey:'file', role:'assistant', turnId:'turn', sequence:2n,
    attachment:{path:'/mnt/conversation/file/图片.png', name:'图片.png'}})
  const answer = create(ChatMessageSchema, {id:'answer', sendKey:'answer', role:'assistant', turnId:'turn', sequence:3n, text:'见附件'})
  const groups = buildAgentTurnGroups([input, file, answer], 0n, new Map())
  expect(groups.byMessage.get(file.id)).toBe('turn')
  expect(groups.entries[0]).toEqual({id:'turn', targetMessageId:'request', inputMessageId:'request', prompt:'发给我', reply:'见附件'})
  expect(messageDisplayText(file)).toBe('图片.png')
})

test('纯附件轮次用文件名生成导航摘要', () => {
  const input = create(ChatMessageSchema, {id:'input-file', sendKey:'input-file', role:'user', turnId:'turn', sequence:1n,
    attachment:{path:'/mnt/conversation/input/file.txt', name:'输入.txt'}})
  const output = create(ChatMessageSchema, {id:'output-file', sendKey:'output-file', role:'assistant', turnId:'turn', sequence:2n,
    attachment:{path:'/mnt/conversation/output/file.txt', name:'输出.txt'}})
  const groups = buildAgentTurnGroups([input, output], 0n, new Map())
  expect(groups.entries[0]).toEqual({id:'turn', targetMessageId:'input-file', inputMessageId:'input-file', prompt:'输入.txt', reply:'输出.txt'})
})
