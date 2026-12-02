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

export function watchUpdateWorker(registration: ServiceWorkerRegistration, publish: (state: PwaWorkerState) => void) {
  let installing: ServiceWorker | null = null
  let downloadFailed = false
  function refresh() {
    if (registration.active && installing?.state === 'redundant') downloadFailed = true
    if (installing !== registration.installing) {
      installing?.removeEventListener('statechange', refresh)
      installing = registration.installing
      installing?.addEventListener('statechange', refresh)
      if (installing?.state === 'installing') downloadFailed = false
    }
    const waiting = registration.active && registration.waiting?.state === 'installed' ? registration.waiting : null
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

export function activeBuildVersion(worker: ServiceWorker) {
  return new Promise<string | undefined>(resolve => {
    const {port1, port2} = new MessageChannel()
    function finish(version?: string) {
      clearTimeout(timer)
      port1.close()
      resolve(version)
    }
    const timer = setTimeout(finish, 2500)
    port1.onmessage = event => finish(typeof event.data === 'string' ? event.data : undefined)
    port1.onmessageerror = () => finish()
    try {
      worker.postMessage({type: 'GET_VERSION'}, [port2])
    } catch {
      port2.close()
      finish()
    }
  })
}
