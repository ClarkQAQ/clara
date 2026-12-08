import { describe, expect, test } from 'bun:test'
import { create } from '@bufbuild/protobuf'
import { EventSchema, TurnSchema } from './src/rpc/cloud/v1/conversations_pb'
import { conversationFaceState, readFaceReaction } from './src/conversation-face'

const running = create(TurnSchema, {id: 'current', state: 'running', startedAt: 10n})
const base = {online: true, paused: false, heartbeatRunning: false, organizing: false, turns: [running], events: [], running, queued: false}

describe('personal Agent avatar state', () => {
  test('past failures and tool activity do not override the current run', () => {
    const failed = create(TurnSchema, {id: 'old', state: 'failed', startedAt: 1n})
    const tool = create(EventSchema, {turnId: failed.id, kind: 'tool', sequence: 1n})
    expect(conversationFaceState({...base, turns: [failed, running], events: [tool]})).toBe('thinking')
    expect(conversationFaceState({...base, turns: [failed], running: undefined})).toBe('error')
  })

  test('connection, pause, and confirmation take precedence over work', () => {
    const turn = create(TurnSchema, {...running, requiresConfirmation: true})
    const context = {...base, turns: [turn], running: turn, organizing: true}
    expect(conversationFaceState(context)).toBe('waiting')
    expect(conversationFaceState({...context, paused: true})).toBe('paused')
    expect(conversationFaceState({...context, paused: true, online: false})).toBe('connecting')
  })

  test('a heartbeat shows work while older runs need attention or messages are queued', () => {
    const interrupted = create(TurnSchema, {id: 'old', state: 'interrupted', requiresConfirmation: true})
    const context = {...base, heartbeatRunning: true, turns: [interrupted], running: undefined, queued: true}
    expect(conversationFaceState(context)).toBe('working')
    expect(conversationFaceState({...context, paused: true})).toBe('paused')
    expect(conversationFaceState({...context, online: false})).toBe('connecting')
    expect(conversationFaceState({...context, heartbeatRunning: false})).toBe('waiting')
  })

  test('returns to thinking after a tool finishes and shows idle when the run is complete', () => {
    const call = create(EventSchema, {turnId: running.id, kind: 'tool.call', sequence: 1n})
    const result = create(EventSchema, {turnId: running.id, kind: 'tool.result', sequence: 2n})
    expect(conversationFaceState({...base, events: [call]})).toBe('working')
    expect(conversationFaceState({...base, events: [call, result]})).toBe('thinking')
    expect(conversationFaceState({...base, running: undefined, turns: [create(TurnSchema, {...running, state: 'completed'})]})).toBe('idle')
  })
})

test('avatar reactions expire and reject malformed or unknown events', () => {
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

test('accepts all fourteen emotions and rejects workflow states as emotions', () => {
  const event = (expression: string) => create(EventSchema, {
    sequence: 20n, kind: 'face.expression', text: JSON.stringify({expression, expires_at: 5000}),
  })
  for (const expression of [
    'gentle', 'happy', 'shy', 'surprised', 'wink', 'concerned', 'love', 'affirm', 'curious', 'refuse',
    'laugh', 'skeptical', 'relieved', 'sad',
  ]) {
    expect(readFaceReaction(event(expression), 1000)?.expression).toBe(expression)
  }
  for (const expression of ['input', 'working', 'success', 'failed']) {
    expect(readFaceReaction(event(expression), 1000)).toBeUndefined()
  }
})
