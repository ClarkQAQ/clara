import { afterEach, beforeEach, expect, test } from 'bun:test'
import { uploadRequest } from './src/upload-request'

class UploadRequestFixture extends EventTarget {
  static last: UploadRequestFixture | undefined
  readonly upload = new EventTarget()
  readonly requestHeaders = new Headers()
  status = 0
  statusText = ''
  response: Blob | null = null
  rawHeaders = ''
  requestBody?: BodyInit | null
  requestMethod?: string
  requestURL?: string

  constructor() {
    super()
    UploadRequestFixture.last = this
  }

  open(method: string, url: string) {
    this.requestMethod = method
    this.requestURL = url
  }

  setRequestHeader(name: string, value: string) {
    this.requestHeaders.set(name, value)
  }

  getAllResponseHeaders() {
    return this.rawHeaders
  }

  send(body: BodyInit | null) {
    this.requestBody = body
  }

  abort() {
    this.finish('abort')
  }

  finish(event: 'load' | 'abort' | 'error') {
    this.dispatchEvent(new Event(event))
    this.dispatchEvent(new Event('loadend'))
  }
}

const originalXHR = Object.getOwnPropertyDescriptor(globalThis, 'XMLHttpRequest')
const url = new URL('https://clara.example/api/files')

beforeEach(() => {
  UploadRequestFixture.last = undefined
  Object.defineProperty(globalThis, 'XMLHttpRequest', {configurable: true, value: UploadRequestFixture})
})

afterEach(() => {
  if (originalXHR) Object.defineProperty(globalThis, 'XMLHttpRequest', originalXHR)
  else Reflect.deleteProperty(globalThis, 'XMLHttpRequest')
})

test('reports bytes sent and exposes the server error response', async () => {
  const progress: unknown[] = []
  const body = new File(['document'], 'manual.txt')
  const response = uploadRequest(url, {method: 'PUT', headers: {'If-Match': '"revision"'}, body}, value => progress.push(value))
  const request = UploadRequestFixture.last!
  expect(request.requestMethod).toBe('PUT')
  expect(request.requestURL).toBe(url.href)
  expect(request.requestBody).toBe(body)
  expect(request.requestHeaders.get('If-Match')).toBe('"revision"')
  request.upload.dispatchEvent(Object.assign(new Event('progress'), {lengthComputable: false, loaded: 0, total: 0}))
  request.upload.dispatchEvent(Object.assign(new Event('progress'), {lengthComputable: true, loaded: 2, total: 8}))
  request.upload.dispatchEvent(new Event('load'))
  expect(progress).toEqual([0, undefined, 25, 'processing'])

  request.status = 409
  request.rawHeaders = 'Content-Type: application/json\r\nClara-Error-Code: resource_exists\r\n'
  request.response = new Blob(['{"conflicts":["manual"]}'])
  request.finish('load')
  const result = await response
  expect(result.status).toBe(409)
  expect(result.headers.get('Clara-Error-Code')).toBe('resource_exists')
  expect(await result.json()).toEqual({conflicts: ['manual']})
})

test('handles empty responses and aborts an active request', async () => {
  const body = new Blob(['document'])
  const complete = uploadRequest(url, {body}, () => {})
  const completedRequest = UploadRequestFixture.last!
  completedRequest.status = 204
  completedRequest.response = new Blob()
  completedRequest.finish('load')
  expect((await complete).body).toBeNull()

  const controller = new AbortController()
  const aborted = uploadRequest(url, {body, signal: controller.signal}, () => {})
  controller.abort()
  await expect(aborted).rejects.toMatchObject({name: 'AbortError'})
  await expect(uploadRequest(url, {body, signal: controller.signal}, () => {})).rejects.toMatchObject({name: 'AbortError'})
})
