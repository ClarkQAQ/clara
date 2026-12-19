export const pwaUpdateIdleMs = 30_000
export const pwaUpdateIntervalMs = 5 * 60_000
export const pwaAutoUpdateKey = 'clara.pwa.auto-update'

export type PwaUpdateGuard = {dirty?: boolean; busy?: boolean; autoBlocked?: boolean; autoAllowed?: boolean}

export function updateDisposition(guards: Iterable<PwaUpdateGuard>, automatic: boolean, confirmed = false) {
  let dirty = false
  let autoAllowed = false
  let autoBlocked = false
  for (const guard of guards) {
    if (guard.busy) return 'busy'
    dirty ||= !!guard.dirty
    autoAllowed ||= !!guard.autoAllowed
    autoBlocked ||= !!guard.autoBlocked
  }
  if (automatic) return autoAllowed && !autoBlocked && !dirty ? 'ready' : 'wait'
  return dirty && !confirmed ? 'confirm' : 'ready'
}

export type PwaWorkerState = {waiting: ServiceWorker | null; downloading: boolean; downloadFailed: boolean}

export function watchUpdateWorker(registration: ServiceWorkerRegistration, publish: (state: PwaWorkerState) => void,
  ownsWorker: (worker: ServiceWorker) => boolean = () => true) {
  let installing: ServiceWorker | null = null
  let downloadFailed = false
  function refresh() {
    if (registration.active && installing?.state === 'redundant') downloadFailed = true
    const next = registration.installing && ownsWorker(registration.installing) ? registration.installing : null
    if (installing !== next) {
      installing?.removeEventListener('statechange', refresh)
      installing = next
      installing?.addEventListener('statechange', refresh)
      if (installing?.state === 'installing') downloadFailed = false
    }
    const waiting = registration.active && registration.waiting?.state === 'installed' && ownsWorker(registration.waiting) ? registration.waiting : null
    if (waiting) downloadFailed = false
    publish({waiting, downloading: !!registration.active && installing?.state === 'installing', downloadFailed})
  }

  registration.addEventListener('updatefound', refresh)
  refresh()
  return {
    refresh,
    stop() {
      registration.removeEventListener('updatefound', refresh)
      installing?.removeEventListener('statechange', refresh)
    },
  }
}

function queryWorker<T>(worker: ServiceWorker, message: object, timeout: number, parse: (value: unknown) => T | undefined) {
  return new Promise<T | undefined>(resolve => {
    const {port1, port2} = new MessageChannel()
    function finish(value?: T) {
      clearTimeout(timer)
      port1.close()
      resolve(value)
    }
    const timer = setTimeout(finish, timeout)
    port1.onmessage = event => finish(parse(event.data))
    port1.onmessageerror = () => finish()
    try {
      worker.postMessage(message, [port2])
    } catch {
      port2.close()
      finish()
    }
  })
}

export function activeBuildVersion(worker: ServiceWorker) {
  return queryWorker(worker, {type: 'GET_VERSION'}, 2500, value => typeof value === 'string' ? value : undefined)
}

export async function prepareOfflineCache(worker: ServiceWorker, build: string) {
  return await queryWorker(worker, {type: 'PREPARE_OFFLINE_CACHE', build}, 25_000, value => value === true) === true
}
