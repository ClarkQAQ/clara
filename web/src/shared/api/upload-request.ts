import { transferIdle } from './transfer-idle'
import { webTimeouts } from './timeouts'
import { uploadTimeout } from './modules.gen'

const timeoutFor: (url: URL, milliseconds: number) => number = uploadTimeout ?? ((_, value) => value)

export type UploadProgress = (progress: number | 'processing' | undefined) => void

export async function uploadRequest(url: URL, options: RequestInit, onProgress?: UploadProgress, onBytes?: (loaded: number) => void): Promise<Response> {
  const {method = 'POST', headers, body} = options
  const idle = transferIdle(options.signal, timeoutFor(url, webTimeouts.http_timeout))
  const {signal} = idle
  try {
    if (body instanceof ReadableStream) {
      onProgress?.(undefined)
      const tracked = body.pipeThrough(new TransformStream<Uint8Array, Uint8Array>({
        transform(chunk, controller) {
          if (chunk.byteLength) idle.progress()
          controller.enqueue(chunk)
        },
      }), {signal})
      return await fetch(url, {...options, method, body: tracked, signal})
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
        // A relay may now be verifying or storing a file on the server. That
        // stage reports progress to the server, not to this browser.
        if (url.origin === location.origin && !onBytes) idle.stop()
        onProgress?.('processing')
      })
      request.addEventListener('error', () => reject(new TypeError('Network request failed')))
      request.addEventListener('abort', () => reject(signal.reason ?? new DOMException('The operation was aborted', 'AbortError')))
      request.addEventListener('load', () => {
        try {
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
  } finally {
    idle.stop()
  }
}
