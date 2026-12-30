import { webTimeouts } from './timeouts'

// Browsers use a signed 32-bit delay. Recheck the remaining time rather than
// truncating a longer timeout or restarting the timer for every chunk.
export function transferIdle(parent?: AbortSignal | null) {
  const controller = new AbortController()
  const signal = parent ? AbortSignal.any([parent, controller.signal]) : controller.signal
  const timeout = webTimeouts.http_timeout
  let last = performance.now()
  let timer: ReturnType<typeof setTimeout>

  function check() {
    const remaining = timeout - (performance.now() - last)
    if (remaining > 0) timer = setTimeout(check, Math.min(remaining, 0x7fffffff))
    else controller.abort(new DOMException('Transfer timed out', 'TimeoutError'))
  }
  function stop() {
    clearTimeout(timer)
    signal.removeEventListener('abort', stop)
  }
  signal.throwIfAborted()
  signal.addEventListener('abort', stop, {once: true})
  check()
  return {signal, stop, progress() { last = performance.now() }}
}

export async function downloadRequest(url: URL | string, options: RequestInit = {}) {
  const idle = transferIdle(options.signal)
  try {
    const response = await fetch(url, {...options, signal: idle.signal})
    if (!response.ok || !response.body) {
      idle.stop()
      return response
    }
    const reader = response.body.getReader()
    const body = new ReadableStream<Uint8Array>({
      async pull(controller) {
        try {
          const {value, done} = await reader.read()
          if (done) {
            idle.stop()
            controller.close()
          } else {
            if (value.byteLength) idle.progress()
            controller.enqueue(value)
          }
        } catch (error) {
          idle.stop()
          controller.error(idle.signal.reason ?? error)
        }
      },
      cancel(reason) {
        idle.stop()
        return reader.cancel(reason)
      },
    })
    return new Response(body, {headers: response.headers, status: response.status, statusText: response.statusText})
  } catch (error) {
    idle.stop()
    throw idle.signal.reason ?? error
  }
}
