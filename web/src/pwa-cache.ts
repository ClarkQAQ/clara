const cachePrefix = 'clara-web-'

function withPwaLock<T>(name: string, run: () => Promise<T>, signal?: AbortSignal): Promise<T> {
  const locks = navigator.locks
  return locks ? locks.request(name, {signal}, () => run()) : run()
}

export function withPwaRegistration<T>(run: () => Promise<T>): Promise<T> {
  return withPwaLock('clara-web-registration', run)
}

export function withPwaCacheLock<T>(run: () => Promise<T>, signal?: AbortSignal): Promise<T> {
  return withPwaLock('clara-web-caches', run, signal)
}

export function pwaCacheName(build: string) {
  return cachePrefix + build
}

export function isPwaCache(name: string) {
  return /^clara-web-[a-f0-9]{16}$/.test(name)
}

export async function hasPwaShell(build: string) {
  return !!await caches.match('/', {cacheName: pwaCacheName(build)})
}

export function clearPwaCaches(): Promise<void> {
  return withPwaCacheLock(async () => {
    const names = (await caches.keys()).filter(isPwaCache)
    const removals = await Promise.allSettled(names.map(async name => caches.delete(name)))
    const failures = removals.flatMap(result => result.status === 'rejected' ? [result.reason] : [])
    if (failures.length) throw new AggregateError(failures, 'Unable to clear Clara application caches')
  })
}
