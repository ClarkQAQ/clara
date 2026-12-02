import {expect, test} from 'bun:test'
import {clearPwaCaches, withPwaCacheLock, withPwaRegistration} from './src/pwa-cache'

test('PWA cache cleanup waits for owned deletions and reports partial failure', async () => {
  const first = 'clara-web-0123456789abcdef'
  const second = 'clara-web-abcdef0123456789'
  const other = ['unrelated', 'clara-web-manual', 'clara-web-0123456789abcdef-extra']
  const failure = new Error('Cache deletion failed')
  const attempts: string[] = []
  let finishDeletion!: () => void
  const pending = new Promise<void>(resolve => {finishDeletion = resolve})
  const original = Object.getOwnPropertyDescriptor(globalThis, 'caches')
  Object.defineProperty(globalThis, 'caches', {configurable: true, value: {
    keys: async () => [first, ...other, second],
    delete: async (name: string) => {
      attempts.push(name)
      if (name === first) throw failure
      await pending
      return true
    },
  }})

  try {
    let settled = false
    const result = clearPwaCaches().catch(error => error).finally(() => {settled = true})
    await Bun.sleep(0)
    expect(attempts).toEqual([first, second])
    expect(settled).toBe(false)
    finishDeletion()
    const error = await result
    expect(error).toBeInstanceOf(AggregateError)
    expect(error.errors).toEqual([failure])
  } finally {
    finishDeletion()
    if (original) Object.defineProperty(globalThis, 'caches', original)
    else Reflect.deleteProperty(globalThis, 'caches')
  }
})

test('cache and registration operations use separate locks', async () => {
  const signals: Array<[string, AbortSignal | undefined]> = []
  const original = Object.getOwnPropertyDescriptor(navigator, 'locks')
  Object.defineProperty(navigator, 'locks', {configurable: true, value: {
    request: <T>(name: string, {signal}: LockOptions, task: (lock: object) => Promise<T>) => {
      signals.push([name, signal ?? undefined])
      return task({name})
    },
  }})

  try {
    const {signal} = new AbortController()
    const capture = async (argument?: AbortSignal) => argument
    expect(await withPwaCacheLock(capture, signal)).toBeUndefined()
    expect(await withPwaRegistration(capture)).toBeUndefined()
    expect(signals).toEqual([['clara-web-caches', signal], ['clara-web-registration', undefined]])
  } finally {
    if (original) Object.defineProperty(navigator, 'locks', original)
    else Reflect.deleteProperty(navigator, 'locks')
  }
})
