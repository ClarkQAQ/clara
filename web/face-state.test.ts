import { describe, expect, test } from 'bun:test'
import { create } from '@bufbuild/protobuf'
import { EventSchema, TurnSchema } from './src/rpc/clara/v1/conversations_pb'
import { conversationFaceState, readFaceReaction } from './src/conversation-face'

const running = create(TurnSchema, {id: 'current', state: 'running', startedAt: 10n})
const base = {online: true, paused: false, organizing: false, turns: [running], events: [], running, queued: false}

describe('会话头像语义', () => {
  test('历史失败不覆盖新工作，未回答问题只属于当前运行', () => {
    const failed = create(TurnSchema, {id: 'old', state: 'failed', startedAt: 1n})
    const question = create(EventSchema, {turnId: 'old', kind: 'question', sequence: 1n})
    expect(conversationFaceState({...base, turns: [failed, running], events: [question]})).toBe('thinking')
    question.turnId = running.id
    expect(conversationFaceState({...base, events: [question]})).toBe('waiting')
    const answer = create(EventSchema, {turnId: running.id, kind: 'question.answered', sequence: 2n})
    expect(conversationFaceState({...base, events: [question, answer]})).toBe('thinking')
  })

  test('连接、暂停和待核对优先于工作，计划审批也等待用户', () => {
    const turn = create(TurnSchema, {...running, requiresConfirmation: true})
    const context = {...base, turns: [turn], running: turn, organizing: true}
    expect(conversationFaceState(context)).toBe('waiting')
    expect(conversationFaceState({...context, paused: true})).toBe('paused')
    expect(conversationFaceState({...context, paused: true, online: false})).toBe('connecting')
    expect(conversationFaceState({...base, running: undefined, turns: [], awaitingPlan: true})).toBe('waiting')
  })

  test('流中工具完成后恢复思考，完成记录呈现空闲', () => {
    const call = create(EventSchema, {turnId: running.id, kind: 'tool.call', sequence: 1n})
    const result = create(EventSchema, {turnId: running.id, kind: 'tool.result', sequence: 2n})
    expect(conversationFaceState({...base, events: [call]})).toBe('working')
    expect(conversationFaceState({...base, events: [call, result]})).toBe('thinking')
    expect(conversationFaceState({...base, running: undefined, turns: [create(TurnSchema, {...running, state: 'completed'})]})).toBe('idle')
  })
})

test('表情期限不会延续，损坏或非白名单事件不显示', () => {
  const event = (text: string) => create(EventSchema, {sequence: 102n, kind: 'face.expression', text})
  expect(readFaceReaction(event('{'), 1000)).toBeUndefined()
  expect(readFaceReaction(event('null'), 1000)).toBeUndefined()
  expect(readFaceReaction(event('{"expression":"thinking","expires_at":2000}'), 1000)).toBeUndefined()
  expect(readFaceReaction(event('{"expression":"happy","expires_at":1000}'), 1000)).toBeUndefined()
  expect(readFaceReaction(event('{"expression":"happy","expires_at":"2000"}'), 1000)).toBeUndefined()
  const reaction = event('{"expression":"shy","expires_at":4000}')
  expect(readFaceReaction(reaction, 3000)).toEqual({expression: 'shy', expiresAt: 4000, key: '102'})
  expect(readFaceReaction(reaction, 4000)).toBeUndefined()
})

test('十种情绪可读取，业务状态仍不能冒充情绪', () => {
  const event = (expression: string) => create(EventSchema, {
    sequence: 20n, kind: 'face.expression', text: JSON.stringify({expression, expires_at: 5000}),
  })
  for (const expression of ['gentle', 'happy', 'shy', 'surprised', 'wink', 'concerned', 'love', 'affirm', 'curious', 'refuse']) {
    expect(readFaceReaction(event(expression), 1000)?.expression).toBe(expression)
  }
  for (const expression of ['input', 'working', 'success', 'failed']) {
    expect(readFaceReaction(event(expression), 1000)).toBeUndefined()
  }
})
