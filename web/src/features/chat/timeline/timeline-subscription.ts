import { ConnectError } from '@connectrpc/connect'
import { type Event } from '../../../rpc/cloud/v1/conversations_pb'

export type TimelineSubscriber = (id: string, after: bigint, signal: AbortSignal) => AsyncIterable<Event>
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

export function timelineSubscription(id: string, after: bigint) {
  let writer!: ReadableStreamDefaultController<Event>
  let open = true
  const events = new ReadableStream<Event>({start(controller) { writer = controller }}, {highWaterMark: 1024})
  return {
    id,
    after,
    events,
    push(event: Event) {
      if (!open || (writer.desiredSize ?? 0) <= 0) return false
      writer.enqueue(event)
      return true
    },
    close(error?: ConnectError) {
      if (!open) return
      open = false
      if (error) writer.error(error)
      else writer.close()
    },
  }
}
