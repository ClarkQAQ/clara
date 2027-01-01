import { transferIdle } from './transfer-idle'
import { webTimeouts } from './timeouts'
import { uploadTimeout } from './modules.gen'
import { DisplayError, isNetworkError } from '../errors/errors'
import { t } from '../i18n'

const timeoutFor: (url: URL, milliseconds: number) => number = uploadTimeout ?? ((_, value) => value)

export type UploadProgress = (progress: number | 'processing' | undefined) => void
export type UploadInit = RequestInit & {idleTimeoutMs?: number}

export async function uploadRequest(url: URL, options: UploadInit, onProgress?: UploadProgress, onBytes?: (loaded: number) => void): Promise<Response> {
  const idle = transferIdle(options.signal, timeoutFor(url, options.idleTimeoutMs ?? webTimeouts.upload_idle_timeout))
  let response: Response
  try {
    response = await send(url, options, idle, onProgress, onBytes)
  } catch (error) {
    options.signal?.throwIfAborted()
    if (idle.signal.aborted) throw new DisplayError(() => t('error.reason.upload_idle_timeout'))
    if (isNetworkError(error)) throw new DisplayError(() => t('error.uploadUnconfirmed'))
    throw error
  } finally {
    idle.stop()
  }
  if (response.ok || response.headers.has('Clara-Error-Code')) return response
  const status = response.status
  if (onBytes && (status === 408 || (status === 400 && (await response.clone().text()).includes('<Code>RequestTimeout</Code>')))) {
    throw new DisplayError(() => t('error.reason.upload_idle_timeout'))
  }
  if ([408, 504, 522, 524].includes(status)) throw new DisplayError(() => t('error.uploadGatewayTimeout', {status}))
  if ([499, 502, 503, 520].includes(status)) throw new DisplayError(() => t('error.uploadGatewayLost', {status}))
  return response
}

async function send(url: URL, options: RequestInit, idle: ReturnType<typeof transferIdle>, onProgress?: UploadProgress, onBytes?: (loaded: number) => void) {
  const {method = 'POST', headers, body} = options
  const {signal} = idle
  if (body instanceof ReadableStream) {
    onProgress?.(undefined)
    let sent = 0
    const tracked = body.pipeThrough(new TransformStream<Uint8Array, Uint8Array>({
      transform(chunk, controller) {
        if (chunk.byteLength) {
          sent += chunk.byteLength
          idle.progress()
          onBytes?.(sent)
        }
        controller.enqueue(chunk)
      },
      flush() {
        idle.stop()
        onProgress?.('processing')
      },
    }), {signal})
    const request = {...options, method, body: tracked, signal, duplex: 'half' as const}
    return await fetch(url, request)
  }

  return await new Promise<Response>((resolve, reject) => {
    signal.throwIfAborted()
    const request = new XMLHttpRequest()
    request.open(method, url.href)
    request.responseType = 'blob'
    new Headers(headers).forEach((value, name) => request.setRequestHeader(name, value))

    const abort = () => request.abort()
    const cleanup = () => signal.removeEventListener('abort', abort)
    request.addEventListener('loadend', cleanup, {once: true})
    let uploaded = 0
    request.upload.addEventListener('progress', event => {
      if (event.loaded > uploaded) {
        uploaded = event.loaded
        idle.progress()
        onBytes?.(uploaded)
      }
      onProgress?.(event.lengthComputable && event.total > 0 ? Math.min(100, Math.floor(100 * event.loaded / event.total)) : undefined)
    })
    request.upload.addEventListener('load', () => {
      idle.stop()
      onProgress?.('processing')
    })
    request.addEventListener('error', () => reject(new TypeError('Network request failed')))
    request.addEventListener('abort', () => reject(signal.reason ?? new DOMException('The operation was aborted', 'AbortError')))
    request.addEventListener('load', () => {
      try {
        // XHR follows redirects before load. Only confirm the signed destination.
        if (options.redirect === 'error' && request.responseURL !== url.href.split('#')[0]) {
          throw new DisplayError(() => t('shared.storageWrite'))
        }
        const responseHeaders = new Headers()
        for (const line of request.getAllResponseHeaders().split('\r\n')) {
          const separator = line.indexOf(':')
          if (separator !== -1) responseHeaders.append(line.slice(0, separator), line.slice(separator + 1).trim())
        }
        const status = request.status
        const responseBody = status === 204 || status === 205 || status === 304 ? null : request.response
        resolve(new Response(responseBody, {status, statusText: request.statusText, headers: responseHeaders}))
      } catch (reason) {
        reject(reason)
      }
    })

    onProgress?.(0)
    signal.throwIfAborted()
    signal.addEventListener('abort', abort, {once: true})
    try {
      request.send(body)
    } catch (reason) {
      cleanup()
      reject(reason)
    }
  })
}
