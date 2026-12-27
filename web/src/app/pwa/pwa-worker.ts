/// <reference lib="webworker" />

import {isAppPage} from '../routing/app-routes'
import {hasPwaShell, isPwaCache, pwaCacheName, withPwaCacheLock} from './pwa-cache'

declare const CLARA_BUILD: string
declare const CLARA_PRECACHE_ASSETS: string[]

const worker = self as unknown as ServiceWorkerGlobalScope
const cacheName = pwaCacheName(CLARA_BUILD)
const precacheAssets = new Set(CLARA_PRECACHE_ASSETS)

worker.addEventListener('install', event => {
  event.waitUntil(withPwaCacheLock(precache))
})

async function precache(signal?: AbortSignal) {
  const shell = await fetch('/', {cache: 'reload', signal})
  if (!shell.ok || !(await shell.clone().text()).includes(`<meta name="clara-build" content="${CLARA_BUILD}"`)) {
    throw new Error('App shell does not match the service worker build')
  }
  const existing = await caches.has(cacheName)
  try {
    const cache = await caches.open(cacheName)
    await cache.addAll(CLARA_PRECACHE_ASSETS.map(path => new Request(path, {signal})))
    signal?.throwIfAborted()
    await cache.put('/', shell)
  } catch (error) {
    if (!existing) await caches.delete(cacheName).catch(() => {})
    throw error
  }
}

worker.addEventListener('activate', event => {
  event.waitUntil(activate())
})

async function activate() {
  await withPwaCacheLock(pruneCaches)
  await worker.clients.claim()
}

async function pruneCaches() {
  const previous = (await caches.keys()).filter(name => isPwaCache(name) && name !== cacheName)
  if (previous.length <= 1) return
  const clients = await worker.clients.matchAll({type: 'window', includeUncontrolled: true})
  const builds = await Promise.all(clients.filter(client => {
    const {pathname, search} = new URL(client.url)
    return isAppPage(pathname, search)
  }).map(clientBuild))
  if (!builds.every(build => build !== undefined)) return
  const pinned = new Set(builds.map(pwaCacheName))
  await Promise.all(previous.slice(0, -1).filter(name => !pinned.has(name)).map(name => caches.delete(name)))
}

function clientBuild(client: Client) {
  return new Promise<string | undefined>(resolve => {
    const {port1, port2} = new MessageChannel()
    const timeout = setTimeout(finish, 500)
    function finish(build?: string) {
      clearTimeout(timeout)
      port1.close()
      resolve(build)
    }
    port1.onmessage = ({data}) => finish(typeof data === 'string' && /^[a-f0-9]{16}$/.test(data) ? data : undefined)
    try {
      client.postMessage({type: 'GET_CLIENT_VERSION'}, [port2])
    } catch {
      finish()
    }
  })
}

worker.addEventListener('message', event => {
  if (event.data?.type === 'GET_VERSION') event.ports[0]?.postMessage(CLARA_BUILD)
  if (event.data?.type === 'SKIP_WAITING') event.waitUntil(worker.skipWaiting())
  if (event.data?.type === 'PREPARE_OFFLINE_CACHE') {
    const port = event.ports[0]
    if (port) event.waitUntil(prepareOfflineCache(event.data.build).then(ready => port.postMessage(ready)))
  }
})

async function prepareOfflineCache(build: unknown) {
  if (build !== CLARA_BUILD) return false
  const controller = new AbortController()
  const timeout = setTimeout(() => controller.abort(), 20_000)
  try {
    await withPwaCacheLock(async () => {
      if (!await hasPwaShell(CLARA_BUILD)) await precache(controller.signal)
    }, controller.signal)
    if (controller.signal.aborted) return false
    await worker.clients.claim()
    return !controller.signal.aborted
  } catch {
    return false
  } finally {
    clearTimeout(timeout)
  }
}

worker.addEventListener('fetch', event => {
  const request = event.request
  const url = new URL(request.url)
  if (request.method !== 'GET' || url.origin !== worker.location.origin || request.headers.has('range')) return

  if (request.mode === 'navigate') {
    if (isAppPage(url.pathname, url.search)) event.respondWith(serveShell(request))
    return
  }
  const versioned = url.pathname.startsWith('/assets/versioned/')
  if (!versioned && !precacheAssets.has(url.pathname)) return

  const result = serveAsset(request, versioned)
  event.respondWith(result.then(({response}) => response))
  event.waitUntil(result.then(({write}) => write).catch(() => {}))
})

async function serveShell(request: Request) {
  const cached = await caches.match('/', {cacheName}).catch(() => undefined)
  return cached ?? fetch(request)
}

async function serveAsset(request: Request, versioned: boolean): Promise<{response: Response; write?: Promise<void>}> {
  const cached = await findAsset(request, versioned).catch(() => undefined)
  if (cached) return {response: cached}

  const response = await fetch(request)
  if (!versioned || response.status !== 200 || response.redirected) return {response}
  const copy = response.clone()
  return {response, write: persistAsset(request, copy)}
}

async function persistAsset(request: Request, response: Response) {
  try {
    await withPwaCacheLock(async () => {
      if (!await hasPwaShell(CLARA_BUILD)) return
      const cache = await caches.open(cacheName)
      if (await cache.match('/')) await cache.put(request, response)
    })
  } finally {
    if (!response.bodyUsed) void response.body?.cancel().catch(() => {})
  }
}

async function findAsset(request: Request, versioned: boolean) {
  // Module requests can carry Origin while precache requests do not. The content hash identifies the asset.
  const current = await caches.match(request, {cacheName, ignoreVary: versioned})
  if (current || !versioned) return current

  const previous = (await caches.keys()).filter(name => isPwaCache(name) && name !== cacheName)
  for (const name of previous.reverse()) {
    const cached = await caches.match(request, {cacheName: name, ignoreVary: true})
    if (cached) return cached
  }
}
