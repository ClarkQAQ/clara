import { describe, expect, test } from 'bun:test'
import { activeBuildVersion, prepareOfflineCache, updateDisposition, watchUpdateWorker, type PwaWorkerState } from './src/pwa-update'

function worker(state: ServiceWorkerState) {
  return Object.assign(new EventTarget(), {state})
}

function registration(active: ReturnType<typeof worker> | null) {
  return Object.assign(new EventTarget(), {active, waiting: null as ReturnType<typeof worker> | null,
    installing: null as ReturnType<typeof worker> | null})
}

describe('PWA update lifecycle', () => {
  test('requires an idle work surface with no blocking work to apply automatically', () => {
    expect(updateDisposition([], true)).toBe('wait')
    expect(updateDisposition([{autoAllowed: true}], true)).toBe('ready')
    expect(updateDisposition([{autoAllowed: true}, {dirty: true}], true)).toBe('wait')
    expect(updateDisposition([{autoAllowed: true}, {autoBlocked: true}], true)).toBe('wait')
    expect(updateDisposition([{autoAllowed: true}, {busy: true}], true)).toBe('busy')
  })

  test('asks before discarding drafts and waits for active submissions even after confirmation', () => {
    expect(updateDisposition([{autoBlocked: true}], false)).toBe('ready')
    expect(updateDisposition([{dirty: true}], false)).toBe('confirm')
    expect(updateDisposition([{dirty: true}], false, true)).toBe('ready')
    expect(updateDisposition([{dirty: true}, {busy: true}], false, true)).toBe('busy')
  })

  test('ignores the first installation and reports a later waiting release', () => {
    const value = registration(null)
    value.waiting = worker('installed')
    const changes: PwaWorkerState[] = []
    const observer = watchUpdateWorker(value as unknown as ServiceWorkerRegistration, state => changes.push(state))
    expect(changes.at(-1)).toEqual({waiting: null, downloading: false, downloadFailed: false})

    value.active = worker('activated')
    value.waiting = null
    value.installing = worker('installing')
    value.dispatchEvent(new Event('updatefound'))
    expect(changes.at(-1)).toEqual({waiting: null, downloading: true, downloadFailed: false})

    const installing = value.installing
    installing.state = 'installed'
    value.waiting = installing
    value.installing = null
    installing.dispatchEvent(new Event('statechange'))
    expect(changes.at(-1)).toEqual({waiting: installing, downloading: false, downloadFailed: false})

    value.waiting = null
    observer.refresh()
    expect(changes.at(-1)?.waiting).toBeNull()

    observer.stop()
    const count = changes.length
    value.dispatchEvent(new Event('updatefound'))
    expect(changes).toHaveLength(count)
  })

  test('shows an existing waiting release and reports a replacement download failure', () => {
    const value = registration(worker('activated'))
    value.waiting = worker('installed')
    const changes: PwaWorkerState[] = []
    const observer = watchUpdateWorker(value as unknown as ServiceWorkerRegistration, state => changes.push(state))
    expect(changes.at(-1)?.waiting).toBe(value.waiting)

    value.waiting = null
    const installing = worker('installing')
    value.installing = installing
    value.dispatchEvent(new Event('updatefound'))
    installing.state = 'redundant'
    value.installing = null
    installing.dispatchEvent(new Event('statechange'))
    expect(changes.at(-1)).toEqual({waiting: null, downloading: false, downloadFailed: true})
    observer.stop()
  })

  test('reads the controller build through a reply port', async () => {
    const active = {postMessage(message: unknown, [port]: [MessagePort]) {
      expect(message).toEqual({type: 'GET_VERSION'})
      port.postMessage('new-build')
      port.close()
    }} as unknown as ServiceWorker
    expect(await activeBuildVersion(active)).toBe('new-build')
  })

  test('prepares only the requested offline build and requires a boolean confirmation', async () => {
    const workerReply = (reply: unknown) => ({postMessage(message: unknown, [port]: [MessagePort]) {
      expect(message).toEqual({type: 'PREPARE_OFFLINE_CACHE', build: 'fresh-build'})
      port.postMessage(reply)
      port.close()
    }}) as unknown as ServiceWorker
    expect(await prepareOfflineCache(workerReply(true), 'fresh-build')).toBe(true)
    expect(await prepareOfflineCache(workerReply('true'), 'fresh-build')).toBe(false)
  })
})
