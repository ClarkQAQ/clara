import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { createHash, randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { mkdtemp, rm } from 'node:fs/promises'
import { request } from 'node:http'
import { createServer as createPortProbe } from 'node:net'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium, firefox } from 'playwright'
import { createServer as createViteServer } from 'vite'
import { verifyLibrary } from './verify-library.mjs'

const webRoot = dirname(fileURLToPath(import.meta.url))
const root = dirname(webRoot)
const scratch = await mkdtemp(join(tmpdir(), 'clara-api-proxy-'))
let backend
let vite

async function unusedPort() {
  const probe = createPortProbe().listen(0, '127.0.0.1')
  await once(probe, 'listening')
  const {port} = probe.address()
  await new Promise((resolve, reject) => probe.close(error => error ? reject(error) : resolve()))
  return port
}

function verifyWebSocket(base, token) {
  return new Promise((resolve, reject) => {
    const key = randomBytes(16).toString('base64')
    const handshake = request(new URL('/api/v1/responses', base), {
      headers: {
        Authorization: 'Bearer ' + token,
        Origin: base,
        Connection: 'Upgrade',
        Upgrade: 'websocket',
        'Sec-WebSocket-Key': key,
        'Sec-WebSocket-Version': '13',
      },
      signal: AbortSignal.timeout(5000),
    })
    handshake.on('upgrade', (response, socket) => {
      socket.destroy()
      try {
        assert.equal(response.statusCode, 101)
        const expectedAccept = createHash('sha1').update(key + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').digest('base64')
        assert.equal(response.headers['sec-websocket-accept'], expectedAccept)
        resolve()
      } catch (error) {
        reject(error)
      }
    })
    handshake.on('response', response => {
      response.resume()
      reject(new Error('Expected WebSocket upgrade through Vite, got HTTP ' + response.statusCode))
    })
    handshake.on('error', reject)
    handshake.end()
  })
}

try {
  const binary = process.env.CLARA_TEST_BINARY ? resolve(process.env.CLARA_TEST_BINARY) : join(scratch, 'clara-cloud')
  if (!process.env.CLARA_TEST_BINARY) {
    execFileSync('go', ['build', '-mod=readonly', '-o', binary, '.'], {cwd:root, stdio:'inherit'})
  }
  const port = await unusedPort()
  const backendOrigin = 'http://127.0.0.1:' + port
  backend = spawn(binary, ['server'], {
    cwd:scratch,
    env:{
      ...process.env,
      LISTEN:'127.0.0.1:' + port, DATA_ROOT:join(scratch, 'data'), DATABASE_URL:'',
      BLOB_BACKEND:'localfs', ACCOUNT_REGISTRATION:'true', MODEL_DEMO:'true',
      MODEL_ENDPOINT:'', OIDC_PROVIDERS:'', GLUGLOG_ENDPOINT:'', DEBUG:'false', STD_LOG_LEVEL:'error',
      SECRETS_CONFIG_KEY:Buffer.alloc(32).toString('base64'),
      WEB_SESSION_KEY:Buffer.alloc(32).toString('base64'),
    },
    stdio:['ignore','ignore','inherit'],
  })
  let ready = false
  for (let attempt = 0; attempt < 80 && backend.exitCode === null; attempt++) {
    try {
      const response = await fetch(backendOrigin + '/api/rpc/clara.v1.CloudService/GetAuthMethods', {
        method:'POST', headers:{'content-type':'application/json', 'connect-protocol-version':'1'}, body:'{}',
      })
      ready = response.ok
      await response.arrayBuffer()
    } catch {}
    if (ready) break
    await new Promise(resolve => setTimeout(resolve, 250))
  }
  assert(ready, 'Clara Cloud API did not start')

  process.env.CLARA_DEV_BACKEND = backendOrigin
  vite = await createViteServer({
    root:webRoot,
    server:{host:'127.0.0.1', port:await unusedPort(), strictPort:true},
  })
  await vite.listen()
  const base = 'http://127.0.0.1:' + vite.httpServer.address().port
  function rpc(method, payload, token) {
    return fetch(base + '/api/rpc/clara.v1.CloudService/' + method, {
      method:'POST',
      headers:{
        'content-type':'application/json', 'connect-protocol-version':'1',
        ...(token ? {authorization:'Bearer ' + token} : {}),
      },
      body:JSON.stringify(payload),
    })
  }

  for (const path of ['/api', '/api?probe=1', '/api/unknown']) {
    const response = await fetch(base + path)
    assert.equal(response.status, 404, path)
    assert(response.headers.get('x-request-id'), path + ' did not reach Go')
  }
  const page = await fetch(base + '/admin/requests')
  assert.equal(page.status, 200)
  assert.match(page.headers.get('content-type') ?? '', /^text\/html/)
  assert.equal((await fetch(base + '/assets/clara/gentle.png')).status, 200)
  for (const path of [
    '/api-example', '/files?path=/fixture', '/library/memory', '/rpc/swagger',
    '/oidc/fixture/start', '/v1/models', '/admin/request-logs/export/stale',
  ]) {
    const response = await fetch(base + path, {headers:{accept:'text/html'}})
    assert.equal(response.status, 404, path)
    assert.equal(response.headers.get('x-request-id'), null)
  }

  const registered = await rpc('Register', {email:'proxy@example.test', password:'vite-proxy-password'})
  assert.equal(registered.status, 200)
  const {token} = await registered.json()
  const rotated = await rpc('RotateAPIKey', {}, token)
  assert.equal(rotated.status, 200)
  const {token:apiKey} = await rotated.json()
  const health = await fetch(base + '/api/v1/healthz', {headers:{authorization:'Bearer ' + apiKey}})
  assert.equal(await health.text(), 'ok\n')
  await verifyWebSocket(base, apiKey)
  console.log('Vite to Go: API boundary and model WebSocket passed')

  for (const [name, runtime, executablePath] of [
    ['chromium', chromium, process.env.CHROMIUM_EXECUTABLE],
    ['firefox', firefox, process.env.FIREFOX_EXECUTABLE],
  ]) {
    const browser = await runtime.launch({executablePath})
    try {
      await verifyLibrary(browser, {base, name:'vite-' + name, mobile:false, viewport:{width:1440, height:900}, results:scratch, rpc})
      console.log(name + ': personalization and file transfers through Vite passed')
    } finally {
      await browser.close()
    }
  }
} finally {
  await vite?.close()
  if (backend && backend.exitCode === null && backend.signalCode === null) {
    const exit = once(backend, 'exit')
    backend.kill('SIGTERM')
    await exit
  }
  await rm(scratch, {recursive:true, force:true})
}
