import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { createHash, createHmac } from 'node:crypto'
import { mkdtemp, readFile, rm } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { once } from 'node:events'
import { chromium, firefox } from 'playwright'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const dataRoot = await mkdtemp(join(tmpdir(), 'clara-s3-e2e-'))
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jPrsAAAAASUVORK5CYII=', 'base64')
const accessKey = 'fixture-key'
const secretKey = 'fixture-secret'

function listen(server) {
  return new Promise((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => resolve(server.address().port))
  })
}

function close(server) {
  return new Promise((resolve, reject) => server.close(error => error ? reject(error) : resolve()))
}

const portProbe = createServer()
const port = await listen(portProbe)
await close(portProbe)
const backendOrigin = `http://127.0.0.1:${port}`
let appOrigin = backendOrigin
const s3 = createMockS3()
const s3Port = await listen(s3.server)
const s3Origin = `http://127.0.0.1:${s3Port}`
const executable = process.env.CLARA_TEST_BINARY || 'go'
let devServer
let server
try {
  if (process.env.CLARA_TEST_DEV_PROXY === '1') {
    const {createServer: createViteServer} = await import('vite')
    process.env.CLARA_DEV_BACKEND = backendOrigin
    devServer = await createViteServer({
      root: join(root, 'web'),
      logLevel: 'error',
      server: {host: '127.0.0.1', port: 0},
    })
    await devServer.listen()
    const address = devServer.httpServer.address()
    appOrigin = `http://127.0.0.1:${address.port}`
  }

  server = spawn(executable, process.env.CLARA_TEST_BINARY ? ['server'] : ['run', '.', 'server'], {
    cwd: root,
    env: {
      ...process.env,
      LISTEN: `127.0.0.1:${port}`,
      DATA_ROOT: dataRoot,
      DATABASE_URL: '',
      WEB_ROOT: join(root, 'web', 'dist'),
      WEB_PUBLIC_URL: appOrigin,
      ACCOUNT_REGISTRATION: 'true',
      MODEL_DEMO: 'true',
      STD_LOG_LEVEL: 'error',
      SECRETS_CONFIG_KEY: Buffer.alloc(32).toString('base64'),
      WEB_SESSION_KEY: Buffer.alloc(32).toString('base64'),
      BLOB_BACKEND: 's3fs',
      S3_ENDPOINT: s3Origin,
      S3_PUBLIC_ENDPOINT: s3Origin,
      S3_REGION: 'us-east-1',
      S3_BUCKET: 'fixture',
      S3_PREFIX: 'browser/',
      S3_ACCESS_KEY_ID: accessKey,
      S3_SECRET_ACCESS_KEY: secretKey,
      S3_SESSION_TOKEN: '',
      S3_UPLOAD_MODE: 'presigned',
      S3_DOWNLOAD_MODE: 'redirect',
      S3_CDN_URL: '',
      S3_CDN_SIGNING_HOST: '',
      S3_CDN_PUBLIC_BUCKET: '',
      S3_CDN_SIGNED: 'true',
      S3_PRESIGN_TTL: '5m',
    },
    stdio: ['ignore', 'ignore', 'inherit'],
    detached: true,
  })

  let ready = false
  for (let attempt = 0; attempt < 80 && !ready; attempt++) {
    try { ready = (await fetch(backendOrigin)).ok } catch {}
    if (!ready) await new Promise(resolve => setTimeout(resolve, 250))
  }
  assert(ready, 'Clara Cloud did not start')

  for (const [engine, runtime, executablePath] of [
    ['chromium', chromium, process.env.CHROMIUM_EXECUTABLE],
    ['firefox', firefox, process.env.FIREFOX_EXECUTABLE],
  ]) {
    const registered = await fetch(appOrigin + '/api/rpc/clara.v1.CloudService/Register', {
      method: 'POST',
      headers: {'content-type': 'application/json', 'connect-protocol-version': '1'},
      body: JSON.stringify({email: engine + '@transfer.test', password: 's3-browser-password'}),
    })
    assert(registered.ok, await registered.clone().text())
    const {token} = await registered.json()
    const browser = await runtime.launch({executablePath})
    try {
      const context = await browser.newContext({acceptDownloads: true})
      const page = await context.newPage()
      page.setDefaultTimeout(8000)
      await page.addInitScript(value => localStorage.setItem('clara-session', value), token)
      await page.goto(appOrigin)
      await page.getByRole('navigation', {name: '主导航'}).getByRole('button', {name: '资料空间', exact: true}).click()
      await page.getByRole('complementary', {name: '资料空间导航', exact: true}).getByRole('button', {name: '贴纸', exact: true}).click()
      const name = engine + '.png'
      const startCount = s3.uploads.length
      const preflightCount = s3.preflights.length
      const completion = page.waitForResponse(response => {
        const path = new URL(response.url()).pathname
        return response.request().method() === 'POST' && /^\/api\/transfers\/uploads\/[^/]+\/complete$/.test(path)
      })
      await page.getByLabel('贴纸文件').setInputFiles({name, mimeType: 'image/png', buffer: png})
      assert.equal((await completion).status(), 204)
      await page.getByText('已上传 1 张', {exact: true}).waitFor()
      const uploads = s3.uploads.slice(startCount)
      assert.equal(uploads.length, 1)
      assert.equal(uploads[0].contentLength, String(png.length))
      assert.equal(uploads[0].authorization, undefined)
      assert.deepEqual(uploads[0].body, png)
      assert(s3.preflights.slice(preflightCount).some(value => value.includes('if-none-match')))

      const beforeDownload = s3.downloads.length
      const pending = page.waitForEvent('download')
      await page.getByRole('button', {name: '下载贴纸 ' + name, exact: true}).click()
      const file = await pending
      assert.equal(file.suggestedFilename(), name)
      assert.deepEqual(await readFile(await file.path()), png)
      assert.equal(s3.downloads.length, beforeDownload + 1)

      const prepared = await fetch(appOrigin + '/api/transfers/downloads', {
        method: 'POST',
        headers: {'content-type': 'application/json', authorization: 'Bearer ' + token},
        body: JSON.stringify({target: {kind: 'sticker', path: '/' + name}, purpose: 'download'}),
      })
      assert(prepared.ok, await prepared.clone().text())
      const grant = await prepared.json()
      const redirect = await fetch(appOrigin + grant.url, {redirect: 'manual'})
      assert.equal(redirect.status, 302)
      assert.equal(new URL(redirect.headers.get('location')).origin, s3Origin)

      const auth = {authorization: 'Bearer ' + token}
      const wiki = async (method, body) => {
        const response = await fetch(appOrigin + '/api/rpc/clara.v1.KnowledgeSpacesService/' + method, {
          method: 'POST', headers: {...auth, 'content-type': 'application/json', 'connect-protocol-version': '1'},
          body: JSON.stringify(body),
        })
        assert(response.ok, await response.clone().text())
        return response.json()
      }
      const {id: spaceId} = await wiki('CreateSpace', {name: '研发手册'})
      const {id: pageId} = await wiki('CreatePage', {spaceId, title: '部署', markdown: '# 发布\n\n先验证部署。'})
      assert.match((await wiki('GetPage', {spaceId, pageId})).markdown, /先验证部署/)
      const wikiAttachments = appOrigin + '/api/knowledge/spaces/' + spaceId + '/pages/' + pageId + '/attachments'
      const uploaded = await fetch(wikiAttachments + '?name=wiki.png', {method: 'POST', body: png, headers: auth})
      assert.equal(uploaded.status, 201, await uploaded.clone().text())
      const sharedFile = wikiAttachments + '/' + (await uploaded.json()).id
      assert.equal((await fetch(sharedFile, {redirect: 'manual'})).status, 401)
      const shared = await fetch(sharedFile + '?preview=1', {headers: auth, redirect: 'manual'})
      assert.equal(shared.status, 200)
      assert.equal(shared.headers.get('content-type'), 'image/png')
      assert.deepEqual(Buffer.from(await shared.arrayBuffer()), png)
      console.log(engine + ': presigned library transfer and private Wiki S3 storage passed' + (devServer ? ' through Vite' : ''))
    } finally {
      await browser.close()
    }
  }
} finally {
  if (server && server.exitCode === null && server.signalCode === null) {
    const exit = once(server, 'exit')
    try { process.kill(-server.pid, 'SIGTERM') } catch {}
    await exit
  }
  await devServer?.close()
  await close(s3.server)
  await rm(dataRoot, {recursive: true, force: true})
}

function createMockS3() {
  const uploads = []
  const preflights = []
  const downloads = []
  const objects = new Map()
  const server = createServer(async (request, response) => {
    const url = new URL(request.url, 'http://' + request.headers.host)
    if (request.headers.origin === appOrigin) {
      response.setHeader('access-control-allow-origin', appOrigin)
      response.setHeader('access-control-allow-methods', 'PUT, GET, HEAD')
      response.setHeader('access-control-allow-headers', 'content-type, if-none-match')
    }
    if (request.method === 'OPTIONS') {
      preflights.push(request.headers['access-control-request-headers'] ?? '')
      response.writeHead(204).end()
      return
    }
    const signed = url.searchParams.has('X-Amz-Signature')
    if (signed && (request.headers.authorization || !verifySignature(request, url))) {
      response.writeHead(403).end('<Error><Code>SignatureDoesNotMatch</Code></Error>')
      return
    }
    if (signed && request.method === 'GET') downloads.push(url.pathname)
    if (request.method === 'PUT') {
      if (request.headers['if-none-match'] === '*' && objects.has(url.pathname)) {
        response.writeHead(412).end()
        return
      }
      const copySource = request.headers['x-amz-copy-source']
      if (copySource) {
        const source = objects.get(copySource)
        if (!source || source.etag !== request.headers['x-amz-copy-source-if-match']) {
          response.writeHead(412).end()
          return
        }
        objects.set(url.pathname, source)
        response.end('<CopyObjectResult><ETag>' + source.etag + '</ETag></CopyObjectResult>')
        return
      }
      const chunks = []
      for await (const chunk of request) chunks.push(chunk)
      const body = Buffer.concat(chunks)
      if (signed) uploads.push({body, contentLength: request.headers['content-length'], authorization: request.headers.authorization})
      const etag = '"' + createHash('md5').update(body).digest('hex') + '"'
      objects.set(url.pathname, {body, etag})
      response.end()
      return
    }
    if (request.method === 'DELETE') {
      objects.delete(url.pathname)
      response.writeHead(204).end()
      return
    }
    const object = objects.get(url.pathname)
    if (!object) {
      response.writeHead(404).end('<Error><Code>NoSuchKey</Code></Error>')
      return
    }
    response.setHeader('etag', object.etag)
    response.setHeader('content-length', object.body.length)
    for (const field of ['content-disposition', 'content-type', 'cache-control']) {
      const value = url.searchParams.get('response-' + field)
      if (value) response.setHeader(field, value)
    }
    response.end(request.method === 'HEAD' ? undefined : object.body)
  })
  return {server, uploads, preflights, downloads}
}

function verifySignature(request, url) {
  const params = url.searchParams
  const [id, ...scopeParts] = (params.get('X-Amz-Credential') ?? '').split('/')
  if (id !== accessKey || scopeParts.length !== 4) return false
  const signed = params.get('X-Amz-SignedHeaders') ?? ''
  const headers = signed.split(';').map(name => name + ':' + (request.headers[name] ?? '') + '\n').join('')
  const query = url.search.slice(1).split('&').filter(pair => !pair.startsWith('X-Amz-Signature=')).join('&')
  const scope = scopeParts.join('/')
  const digest = createHash('sha256').update([request.method, url.pathname, query, headers, signed, 'UNSIGNED-PAYLOAD'].join('\n')).digest('hex')
  const stringToSign = ['AWS4-HMAC-SHA256', params.get('X-Amz-Date'), scope, digest].join('\n')
  const key = scopeParts.reduce((key, part) => createHmac('sha256', key).update(part).digest(), 'AWS4' + secretKey)
  return params.get('X-Amz-Signature') === createHmac('sha256', key).update(stringToSign).digest('hex')
}
