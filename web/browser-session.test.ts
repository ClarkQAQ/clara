import {expect, test} from 'bun:test'
import {browserId, clearSessionToken, sessionToken, storeBrowserSession, tokenKey} from './src/browser-session'

function memoryStorage() {
  const values = new Map<string, string>()
  return {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => values.set(key, value),
    removeItem: (key: string) => values.delete(key),
    clear: () => values.clear(),
  }
}

async function withStorage(run: () => Promise<void>) {
  const globals = ['localStorage', 'sessionStorage']
  const originals = globals.map(name => Object.getOwnPropertyDescriptor(globalThis, name))
  try {
    for (const name of globals) Object.defineProperty(globalThis, name, {configurable: true, value: memoryStorage()})
    await run()
  } finally {
    globals.forEach((name, index) => {
      const original = originals[index]
      if (original) Object.defineProperty(globalThis, name, original)
      else Reflect.deleteProperty(globalThis, name)
    })
  }
}

test('browser identity stays stable across sign-in and sign-out', () => withStorage(async () => {
  const initialID = await browserId()
  expect(initialID).toMatch(/^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/)
  sessionStorage.setItem(tokenKey, 'delegated')
  expect(sessionToken()).toBe('delegated')
  expect(await storeBrowserSession('confirmed', async token => token)).toBe('confirmed')
  expect(sessionStorage.getItem(tokenKey)).toBeNull()
  expect(sessionToken()).toBe('confirmed')
  localStorage.removeItem(tokenKey)
  expect(await browserId()).toBe(initialID)
  localStorage.clear()
  expect(await browserId()).not.toBe(initialID)
}))

test('a delayed response cannot restore a replaced token', () => withStorage(async () => {
  let returnOldValidation!: () => void
  const delayed = new Promise<void>(resolve => {returnOldValidation = resolve})
  const invalid = new Error('The candidate was revoked')
  let checks = 0
  const prior = storeBrowserSession('prior', async () => {
    if (++checks > 1) throw invalid
    await delayed
  })
  await storeBrowserSession('current', async () => {})
  returnOldValidation()
  await expect(prior).rejects.toBe(invalid)
  expect(checks).toBe(2)
  expect(sessionToken()).toBe('current')
}))

test('a canceled validation leaves the previous session in place', () => withStorage(async () => {
  const controller = new AbortController()
  const reason = new Error('Canceled')
  localStorage.setItem(tokenKey, 'current')
  await expect(storeBrowserSession('canceled', async () => controller.abort(reason), controller.signal)).rejects.toBe(reason)
  expect(sessionToken()).toBe('current')
}))

test('an older logout does not clear a replacement token', () => withStorage(async () => {
  localStorage.setItem(tokenKey, 'current')
  expect(await clearSessionToken(localStorage, 'prior')).toBe(false)
  expect(sessionToken()).toBe('current')
  expect(await clearSessionToken(localStorage, 'current')).toBe(true)
  expect(sessionToken()).toBeNull()
}))
