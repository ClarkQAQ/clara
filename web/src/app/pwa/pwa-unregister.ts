export const pwaScope = '/'
export const pwaScript = '/service-worker.js'
export const pwaResetEpochKey = 'clara.pwa.reset-epoch'

type WorkerScript = Pick<ServiceWorker, 'scriptURL'>
type Registration = {
  scope: string
  active: WorkerScript | null
  installing: WorkerScript | null
  waiting: WorkerScript | null
  unregister: () => Promise<boolean>
}

export type PwaUnregisterResult = 'done' | 'failed' | 'cache-failed'
export type PwaUnregisterStatus = 'idle' | 'running' | PwaUnregisterResult

export function isClaraWorker(worker: WorkerScript | null | undefined, origin: string) {
  return worker?.scriptURL === new URL(pwaScript, origin).href
}

export function isClaraRegistration(registration: Registration | undefined, origin: string) {
  if (!registration || registration.scope !== new URL(pwaScope, origin).href) return false
  const workers = [registration.active, registration.installing, registration.waiting].filter(worker => worker !== null)
  return workers.length > 0 && workers.every(worker => isClaraWorker(worker, origin))
}

let memoryEpoch: string | null = null

export function readPwaResetEpoch() {
  try { memoryEpoch = localStorage.getItem(pwaResetEpochKey) } catch { /* Keep the document's in-memory value. */ }
  return memoryEpoch
}

export function advancePwaResetEpoch() {
  memoryEpoch = crypto.randomUUID()
  try { localStorage.setItem(pwaResetEpochKey, memoryEpoch) } catch { /* Keep the current document fenced. */ }
}

export async function unregisterPwaRegistration(
  lookup: () => Promise<Registration | undefined>, origin: string, clearCaches: () => Promise<void>, cacheOnly = false,
): Promise<PwaUnregisterResult> {
  let registration: Registration | undefined
  let removed = cacheOnly
  if (!cacheOnly) {
    try {
      registration = await lookup()
      if (registration && !isClaraRegistration(registration, origin)) return 'failed'
      removed = !registration || await registration.unregister()
    } catch {
      return 'failed'
    }
  }

  try {
    const current = await lookup()
    if (current) return !removed || current === registration ? 'failed' : 'cache-failed'
    removed = true
    await clearCaches()
    return 'done'
  } catch {
    return removed ? 'cache-failed' : 'failed'
  }
}
