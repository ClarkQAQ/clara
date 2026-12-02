/// <reference lib="webworker" />

import {isAppPage} from './app-routes'

declare const CLARA_BUILD: string
declare const CLARA_PRECACHE_ASSETS: string[]

const worker = self as unknown as ServiceWorkerGlobalScope
const cachePrefix = 'clara-web-'
const cacheName = cachePrefix + CLARA_BUILD
const precacheAssets = new Set(CLARA_PRECACHE_ASSETS)

worker.addEventListener('install', event => {
  event.waitUntil(install())
})

async function install() {
  const shell = await fetch('/', {cache: 'reload'})
  if (!shell.ok || !(await shell.clone().text()).includes(`<meta name="clara-build" content="${CLARA_BUILD}"`)) {
    throw new Error('App shell does not match the service worker build')
  }
  const existing = await caches.has(cacheName)
  try {
    const cache = await caches.open(cacheName)
    await cache.addAll(CLARA_PRECACHE_ASSETS)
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
  const previous = (await caches.keys()).filter(name => name.startsWith(cachePrefix) && name !== cacheName)
  if (previous.length > 1) {
    const clients = await worker.clients.matchAll({type: 'window', includeUncontrolled: true})
    const builds = await Promise.all(clients.filter(client => isAppPage(new URL(client.url).pathname)).map(clientBuild))
    if (builds.every(build => build !== undefined)) {
      const pinned = new Set(builds.map(build => cachePrefix + build))
      await Promise.all(previous.slice(0, -1).filter(name => !pinned.has(name)).map(name => caches.delete(name)))
    }
  }
  await worker.clients.claim()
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
})

worker.addEventListener('fetch', event => {
  const request = event.request
  const url = new URL(request.url)
  if (request.method !== 'GET' || url.origin !== worker.location.origin || request.headers.has('range')) return

  if (request.mode === 'navigate') {
    if (isAppPage(url.pathname)) event.respondWith(serveShell(request))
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
  return {response, write: caches.open(cacheName).then(cache => cache.put(request, copy))}
}

async function findAsset(request: Request, versioned: boolean) {
  const current = await caches.match(request, {cacheName})
  if (current || !versioned) return current

  const previous = (await caches.keys()).filter(name => name.startsWith(cachePrefix) && name !== cacheName)
  for (const name of previous.reverse()) {
    const cached = await caches.match(request, {cacheName: name})
    if (cached) return cached
  }
}
