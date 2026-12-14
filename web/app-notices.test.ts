import { expect, test } from 'bun:test'
import { connectionNotice, nextNotice, updateFeedback } from './src/app-notices'

const worker = {} as ServiceWorker
const available = {applyStatus: 'idle', checkStatus: 'idle', updateWorker: worker, downloading: false, downloadFailed: false} as const

test('keeps an outage open until a successful probe, including the transition back online', () => {
  expect(connectionNotice(null, 'checking')).toBeNull()
  expect(connectionNotice(null, 'offline')).toBe('offline')
  expect(connectionNotice('offline', 'checking')).toBe('offline')
  expect(connectionNotice('offline', 'unreachable')).toBe('unreachable')
  expect(connectionNotice('unreachable', 'reachable')).toBeNull()
})

test('does not reopen a dismissed outage until the next disconnect', () => {
  for (const status of ['offline', 'checking', 'unreachable'] as const) {
    expect(connectionNotice('dismissed', status)).toBe('dismissed')
  }
  const recovered = connectionNotice('dismissed', 'reachable')
  expect(recovered).toBeNull()
  expect(connectionNotice(recovered, 'unreachable')).toBe('unreachable')
})

test('prioritizes a connection issue and defers updates even after dismissing the outage', () => {
  expect(nextNotice('offline', available, null, false)).toBe('offline')
  expect(nextNotice('unreachable', {...available, applyStatus: 'failed'}, null, false)).toBe('unreachable')
  expect(nextNotice('dismissed', available, null, false)).toBeNull()
  expect(nextNotice(null, available, null, false)).toBe('update')
})

test('suppresses the same release while allowing a replacement or activation failure', () => {
  expect(nextNotice(null, available, worker, false)).toBeNull()
  expect(nextNotice(null, {...available, updateWorker: {} as ServiceWorker}, worker, false)).toBe('update')
  expect(nextNotice(null, {...available, applyStatus: 'applying'}, null, false)).toBeNull()
  const failed = {...available, applyStatus: 'failed'} as const
  expect(nextNotice(null, failed, worker, false)).toBe('failed')
  expect(nextNotice(null, failed, worker, true)).toBeNull()
})

test('shows a toast only for a busy update or a completed manual check with no new release', () => {
  const current = {...available, checkStatus: 'finished', updateWorker: null} as const
  expect(updateFeedback({...available, applyStatus: 'busy'})).toBe('busy')
  expect(updateFeedback(current)).toBe('current')
  expect(updateFeedback({...current, checkStatus: 'idle'})).toBeNull()
  expect(updateFeedback({...current, downloading: true})).toBeNull()
  expect(updateFeedback({...current, downloadFailed: true})).toBeNull()
  expect(updateFeedback({...current, updateWorker: worker})).toBeNull()
})

test('allows retry after a failed check or download without an installed update', () => {
  const missing = {...available, updateWorker: null, downloadFailed: true}
  expect(nextNotice(null, missing, null, false)).toBe('failed')
  expect(nextNotice(null, missing, null, true)).toBeNull()
  expect(nextNotice(null, {...missing, checkStatus: 'checking'}, null, false)).toBeNull()
  expect(nextNotice(null, {...missing, downloadFailed: false, checkStatus: 'failed'}, null, false)).toBe('failed')
})
