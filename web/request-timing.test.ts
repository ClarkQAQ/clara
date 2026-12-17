import { expect, test } from 'bun:test'
import { requestDuration, requestTimings } from './src/request-timing'

const first = {startedAt: 1000n, finishedAt: 3000n, retryStartedAt: 0n, priorFailedMs: 0n}
const retry = {startedAt: 4000n, finishedAt: 7000n, retryStartedAt: 1000n, priorFailedMs: 2000n}

test('each log row includes elapsed time since the first request and only its own output', () => {
  expect(requestDuration(first, 9000).total).toBe(2000)
  expect(requestDuration(retry, 9000).total).toBe(6000)
  const metrics = requestTimings(retry, [
    {channel: 'a', result: 'succeeded', duration_ms: 2800, first_output_at: 4500, output_ms: 2500},
  ], 9000)
  expect(metrics).toEqual({
    total: 6000, elapsed: 3000, upstream: 2800, firstOutput: 3500,
    output: 2500, failed: 2000, retryWait: 1000,
  })
})

test('running list and details advance together without changing prior failures or retry gaps', () => {
  const running = {...retry, finishedAt: 0n}
  for (const now of [4000, 5000, 6000]) {
    const metrics = requestTimings(running, [], now)
    expect(metrics.total).toBe(requestDuration(running, now).total)
    expect(metrics.total).toBe(now - 1000)
    expect(metrics.elapsed).toBe(now - 4000)
    expect(metrics.failed).toBe(2000)
    expect(metrics.retryWait).toBe(1000)
  }
})

test('failed candidates and fallback within a successful candidate are counted once', () => {
  const error = (duration_ms: number) => ({at: 4000 + duration_ms, duration_ms, code: 'upstream_error'})
  const metrics = requestTimings(retry, [
    {channel: 'a', result: 'unavailable', duration_ms: 20},
    {channel: 'b', result: 'failed', duration_ms: 400, errors: [error(100), error(380)]},
    {channel: 'c', result: 'succeeded', duration_ms: 2500, errors: [error(50), error(120)]},
  ], 9000)
  expect(metrics.failed).toBe(2000 + 20 + 400 + 120)
  expect(metrics.upstream).toBe(2500 - 120)
  expect(metrics.firstOutput).toBeUndefined()
  expect(metrics.output).toBeUndefined()
})

test('partial output survives cancellation and synthetic errors do not add to failed time', () => {
  const metrics = requestTimings(first, [
    {channel: 'a', result: 'failed', duration_ms: 600},
    {channel: 'b', result: 'canceled', duration_ms: 1300, first_output_at: 2100, output_ms: 800},
    {result: 'failed', duration_ms: 2000},
  ], 9000)
  expect(metrics.failed).toBe(600)
  expect(metrics.upstream).toBeUndefined()
  expect(metrics.firstOutput).toBe(1100)
  expect(metrics.output).toBe(800)
})

test('missing historical timing stays distinct from measured zero milliseconds', () => {
  const legacy = requestTimings(first, [
    {channel: 'a', result: 'failed'}, {channel: 'b', result: 'succeeded'},
  ], 9000)
  expect(legacy.failed).toBeUndefined()
  expect(legacy.upstream).toBeUndefined()
  const instant = requestTimings(first, [
    {channel: 'a', result: 'succeeded', duration_ms: 0, first_output_at: 1000, output_ms: 0},
  ], 9000)
  expect(instant).toMatchObject({failed: 0, retryWait: 0, upstream: 0, firstOutput: 0, output: 0})
})
