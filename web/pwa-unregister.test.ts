import { expect, test } from 'bun:test'
import { isClaraRegistration, unregisterPwaRegistration } from './src/pwa-unregister'

const origin = 'https://clara.example'
const script = {scriptURL: origin + '/service-worker.js'}

function workerRegistration(unregister: () => Promise<boolean> = async () => true) {
  return {scope: origin + '/', active: script, waiting: null, installing: null, unregister}
}

test('matches a Clara registration only at the exact root with only Clara worker scripts', () => {
  const registration = workerRegistration()
  expect(isClaraRegistration(registration, origin)).toBe(true)
  expect(isClaraRegistration({...registration, scope: origin + '/other/'}, origin)).toBe(false)
  expect(isClaraRegistration({...registration, waiting: {scriptURL: origin + '/other.js'}}, origin)).toBe(false)
  expect(isClaraRegistration({...registration, active: null}, origin)).toBe(false)
  expect(isClaraRegistration({...registration, active: null, installing: script}, origin)).toBe(true)
})

test('unregisters Clara and checks the root registration again before clearing the caches', async () => {
  const order: string[] = []
  let registration: ReturnType<typeof workerRegistration> | undefined = workerRegistration(async () => {
    order.push('unregister')
    registration = undefined
    return true
  })
  const result = await unregisterPwaRegistration(async () => { order.push('lookup'); return registration }, origin,
    async () => { order.push('clear') })
  expect(result).toBe('done')
  expect(order).toEqual(['lookup', 'unregister', 'lookup', 'clear'])
})

test('leaves foreign and unsuccessful registrations and their caches alone', async () => {
  const calls: string[] = []
  const unregister = async () => { calls.push('unregister'); return false }
  const registration = workerRegistration(unregister)
  const clear = async () => { calls.push('clear') }
  const foreign = {...registration, active: {scriptURL: origin + '/other.js'}}
  expect(await unregisterPwaRegistration(async () => foreign, origin, clear)).toBe('failed')
  expect(calls).toEqual([])
  expect(await unregisterPwaRegistration(async () => registration, origin, clear)).toBe('failed')
  expect(calls).toEqual(['unregister'])
})

test('allows a concurrent completed unregister and retries a partial cache failure', async () => {
  let registration: ReturnType<typeof workerRegistration> | undefined = workerRegistration(async () => {
    registration = undefined
    return false
  })
  const lookup = async () => registration
  expect(await unregisterPwaRegistration(lookup, origin, async () => { throw new Error('Cache failure') })).toBe('cache-failed')
  let cleared = false
  expect(await unregisterPwaRegistration(lookup, origin, async () => { cleared = true }, true)).toBe('done')
  expect(cleared).toBe(true)
})

test('retains a newer registration and its cache during a cache-only retry', async () => {
  const calls: string[] = []
  const replacement = workerRegistration(async () => { calls.push('replacement unregister'); return true })
  let registration = workerRegistration(async () => { registration = replacement; return true })
  const lookup = async () => registration
  const clear = async () => { calls.push('clear') }
  expect(await unregisterPwaRegistration(lookup, origin, clear)).toBe('cache-failed')
  expect(await unregisterPwaRegistration(lookup, origin, clear, true)).toBe('cache-failed')
  expect(calls).toEqual([])
})
