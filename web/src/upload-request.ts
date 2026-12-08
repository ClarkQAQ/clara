export type UploadProgress = (progress: number | 'processing' | undefined) => void

export function uploadRequest(url: URL, options: RequestInit, onProgress: UploadProgress): Promise<Response> {
  const {method = 'POST', headers, body, signal} = options
  if (body instanceof ReadableStream) {
    onProgress(undefined)
    return fetch(url, {...options, method})
  }

  return new Promise((resolve, reject) => {
    signal?.throwIfAborted()
    const request = new XMLHttpRequest()
    request.open(method, url.href)
    request.responseType = 'blob'
    new Headers(headers).forEach((value, name) => request.setRequestHeader(name, value))

    const abort = () => request.abort()
    const cleanup = () => signal?.removeEventListener('abort', abort)
    request.addEventListener('loadend', cleanup, {once: true})
    request.upload.addEventListener('progress', event => {
      onProgress(event.lengthComputable && event.total > 0 ? Math.min(100, Math.floor(100 * event.loaded / event.total)) : undefined)
    })
    request.upload.addEventListener('load', () => onProgress('processing'))
    request.addEventListener('error', () => reject(new TypeError('Network request failed')))
    request.addEventListener('abort', () => reject(signal?.reason ?? new DOMException('The operation was aborted', 'AbortError')))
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

    onProgress(0)
    signal?.throwIfAborted()
    signal?.addEventListener('abort', abort, {once: true})
    try {
      request.send(body)
    } catch (reason) {
      cleanup()
      reject(reason)
    }
  })
}
