export async function* watchWithHeartbeat<T>(open: (signal: AbortSignal) => AsyncIterable<T>, lifetime: AbortSignal) {
  if (lifetime.aborted) return
  const controller = new AbortController()
  const close = () => controller.abort()
  lifetime.addEventListener('abort', close, {once: true})
  let timer = window.setTimeout(close, 45000)
  try {
    for await (const frame of open(controller.signal)) {
      window.clearTimeout(timer)
      timer = window.setTimeout(close, 45000)
      yield frame
    }
  } finally {
    window.clearTimeout(timer)
    lifetime.removeEventListener('abort', close)
    close()
  }
}

export function retryAfter(signal: AbortSignal, delay: number) {
  return new Promise<void>(resolve => {
    if (signal.aborted) {
      resolve()
      return
    }
    const timer = window.setTimeout(finish, delay)
    function finish() {
      window.clearTimeout(timer)
      signal.removeEventListener('abort', finish)
      resolve()
    }
    signal.addEventListener('abort', finish, { once: true })
  })
}
