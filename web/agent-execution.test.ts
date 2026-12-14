import { expect, test } from 'bun:test'
import { executionStatus, isActiveContextOperation, isActiveTurn, modelPartialReply, modelRetryLabels, turnActivity } from './src/agent-execution'

test('speech recognition has a distinct activity from speech synthesis', () => {
  expect(executionStatus([], [{name: 'speech_recognize', status: 'running'}], false)?.label).toBe('正在识别语音')
  expect(executionStatus([], [{name: 'speech_generate', status: 'running'}], false)?.label).toBe('正在合成语音')
})

test('only a blocking question overrides the current runtime phase', () => {
  const events = [{kind: 'question.async', text: '[]'}]
  expect(turnActivity(events, false)).toBe('working')
  events.push({kind: 'runtime', text: '{"phase":"waiting","wake_at":12345}'}, {kind: 'step', text: ''})
  expect(turnActivity(events, false)).toBe('sleeping')
  expect(turnActivity(events, true)).toBe('question')
  events.push({kind: 'runtime', text: '{"phase":"running"}'})
  expect(turnActivity(events, false)).toBe('working')
  expect(turnActivity(events, true)).toBe('question')
})

test('resume, model and task activity clear stale sleep without mistaking agent waits for sleep', () => {
  const sleep = {kind: 'runtime', text: '{"phase":"waiting"}'}
  for (const kind of ['resume', 'model.start', 'task.wait', 'context.compact']) {
    expect(turnActivity([sleep, {kind, text: ''}], false)).toBe('working')
  }
  for (const text of ['{"phase":"verifying"}', '{"phase":"needs_work"}', '{']) {
    expect(turnActivity([sleep, {kind: 'runtime', text}], false)).toBe('working')
  }
})

test('device snapshots distinguish current work from earlier assistant output and failed waits', () => {
  const tools = [{name: 'wait_agent', status: 'failed'}, {name: 'read', status: 'pending'}]
  expect(executionStatus([], tools, false)?.label).toBe('正在执行')
  tools.push({name: 'wait_agent', status: 'in_progress'})
  expect(executionStatus([], tools, true)?.label).toBe('正在等待子代理')
  tools[1].status = tools[2].status = 'completed'
  expect(executionStatus([], tools, false)?.label).toBe('正在思考')
  expect(executionStatus([], tools, true)).toBeUndefined()
  expect(executionStatus([{kind: 'context.compact', text: ''}], tools, false)?.label).toBe('正在压缩上下文')
})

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
