import { expect, test } from 'bun:test'
import { isActiveContextOperation, isActiveTurn, modelPartialReply, modelRetryLabels } from './src/agent-execution'

test('stopping turns and context operations remain active until they reach a terminal state', () => {
  const stopping = {state: 'stopping'}
  expect([{state: 'completed'}, stopping].find(isActiveTurn)).toBe(stopping)
  expect([{state: 'interrupted'}, stopping].findLast(isActiveContextOperation)).toBe(stopping)

  for (const state of ['completed', 'failed', 'stopped', 'interrupted']) {
    expect(isActiveTurn({state})).toBe(false)
    expect(isActiveContextOperation({state})).toBe(false)
  }
})

test('model retries are scoped to their current request and independent of sibling tasks', () => {
  const model = {kind: 'model.retry', text: JSON.stringify({attempt: 2, limit: 3, delay_ms: 10_000, reason: 'upstream_stream_interrupted'})}
  const task = (scope_id: string) => ({kind: 'model.retry', text: JSON.stringify({scope: 'task', scope_id, attempt: 1, limit: 3})})
  const compact = {kind: 'model.retry', text: JSON.stringify({scope: 'compaction', scope_id: 'operation', attempt: 1, limit: 3})}
  const endFirstTask = {kind: 'model.retry_end', text: JSON.stringify({scope: 'task', scope_id: 'research'})}
  const start = {kind: 'model.start', text: ''}
  const resume = {kind: 'resume', text: ''}
  const events = [model, task('research'), task('pdf'), compact, endFirstTask]

  expect(modelRetryLabels(events, 'main').get('')).toBe('响应中断 · 正在重试（2/3） · 等待 10 秒')
  expect(modelRetryLabels([...events, start], 'main').size).toBe(0)
  expect([...modelRetryLabels([...events, start], 'task').keys()]).toEqual(['pdf'])
  expect(modelRetryLabels([...events, resume], 'task').size).toBe(0)
  expect(modelRetryLabels(events, 'compaction').get('operation')).toBe('正在重试（1/3）')
})

test('failed model partial text remains separate from progress and clears on resume', () => {
  const first = {kind: 'text.delta', text: 'Uncommitted preview'}
  const progress = {kind: 'progress', text: 'Completed step'}
  const partial = {kind: 'model.partial', text: 'Partial answer'}
  const resume = {kind: 'resume', text: ''}

  expect(modelPartialReply([first, progress, partial])).toBe('Partial answer')
  expect(modelPartialReply([first, progress, partial, resume, first])).toBeUndefined()
})
