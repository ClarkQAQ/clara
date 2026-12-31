import { useEffect, useEffectEvent, useState } from 'react'
import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { type PageChanges, PageSubscriptionSchema, type WatchPageEventsResponse } from '../../rpc/cloud/v1/page_events_pb'
import { ErrorDetailSchema } from '../../rpc/cloud/v1/errors_pb'
import { api } from './api'
import { retryAfter, watchWithHeartbeat } from './stream'

type Source = NonNullable<MessageInitShape<typeof PageSubscriptionSchema>['source']>
type Kind = NonNullable<Source['case']>
type Frame = WatchPageEventsResponse['update']
type Result<K extends Kind> = Extract<Frame, {case: K extends 'timeline' ? 'timeline' | 'answerAfter' :
  K extends 'wechatId' ? 'wechat' : K extends 'loginId' ? 'login' : K}>['value']
export type Topic = 'sharing' | 'greetings' | 'security-history' | 'api-key' | 'usage'
  | 'admin-accounts' | 'admin-audit' | 'admin-retention' | 'admin-feedback' | 'admin-blobs' | 'admin-redemptions'
  | 'profile' | 'security' | 'sessions' | 'admin-billing' | 'preferences' | 'calendar' | 'automations' | 'automation-runs' | 'automation-inbox' | 'activity' | 'library' | 'archives' | 'billing'
  | 'devices' | 'admin-devices' | 'containers' | 'terminals' | 'channels' | 'pairing' | 'voice' | 'models' | 'config' | `tasks:${string}`
type Subscription = { source: Source; writer: ReadableStreamDefaultController<Frame> }
const subscriptions = new Map<string, Subscription>()
const listeners = new Set<(change: PageChanges | undefined) => void>()
let nextKey = 0
let updateSubscriptions: (() => void) | undefined

export function usePageChange(topic: Topic | Topic[], receive: (changes?: PageChanges) => void, enabled = true) {
  const handle = useEffectEvent((changes?: PageChanges) => {
    const topics = typeof topic === 'string' ? [topic] : topic
    if (!changes || topics.some(key => changes.topics.includes(key))) receive(changes)
  })
  useEffect(() => {
    if (!enabled) return
    const notify = (changes?: PageChanges) => handle(changes)
    listeners.add(notify)
    return () => { listeners.delete(notify) }
  }, [enabled])
}

export function usePageRevision(topic: Topic | Topic[], enabled = true) {
  const [revision, set] = useState(0)
  usePageChange(topic, () => set(value => value + 1), enabled)
  return revision
}

// Do not retry timeline snapshots while the shared transport is down.
export function waitForPage(signal: AbortSignal) {
  if (signal.aborted || updateSubscriptions) return
  return new Promise<void>(resolve => {
    function ready() {
      listeners.delete(ready)
      signal.removeEventListener('abort', ready)
      resolve()
    }
    listeners.add(ready)
    signal.addEventListener('abort', ready, {once: true})
  })
}

export function usePageConnection(account?: string) {
  useEffect(() => {
    if (!account) return
    const lifetime = new AbortController()
    void connect(lifetime.signal)
    return () => {
      lifetime.abort()
      updateSubscriptions = undefined
    }
  }, [account])
}

async function connect(signal: AbortSignal) {
  let delay = 500
  while (!signal.aborted) {
    if (!navigator.onLine) {
      await new Promise<void>(resolve => {
        function resume() {
          signal.removeEventListener('abort', resume)
          window.removeEventListener('online', resume)
          resolve()
        }
        window.addEventListener('online', resume)
        signal.addEventListener('abort', resume, {once: true})
      })
      if (signal.aborted) return
    }
    const request = new AbortController()
    let failure = new ConnectError('Page disconnected', Code.Unavailable)
    const close = () => request.abort()
    signal.addEventListener('abort', close, {once: true})
    window.addEventListener('offline', close)
    try {
      for await (const {key, update} of watchWithHeartbeat(signal => api.watchPageEvents({}, {signal}), request.signal)) {
        if (request.signal.aborted) break
        if (update.case === 'connectionId') {
          delay = 500
          updateSubscriptions = subscriptionWriter(update.value, request)
          updateSubscriptions()
          for (const listener of listeners) listener(undefined)
        } else if (update.case === 'changes') {
          for (const listener of listeners) listener(update.value)
        } else if (key) {
          const sub = subscriptions.get(key)
          if (!sub) continue
          if (update.case === 'end') {
            subscriptions.delete(key)
            if (update.value.code) {
              const {message, code, detail} = update.value
              sub.writer.error(new ConnectError(message, code, undefined, detail ? [{desc: ErrorDetailSchema, value: detail}] : []))
            } else sub.writer.close()
            updateSubscriptions?.()
          } else if (update.case) sub.writer.enqueue(update)
        }
      }
    } catch (reason) {
      if (!request.signal.aborted) failure = ConnectError.from(reason)
    } finally {
      signal.removeEventListener('abort', close)
      window.removeEventListener('offline', close)
      close()
    }
    if (signal.aborted) return
    updateSubscriptions = undefined
    const expired = failure.code === Code.Unauthenticated || failure.code === Code.PermissionDenied
    for (const [key, sub] of subscriptions) {
      if (!expired && (sub.source.case === 'wechatId' || sub.source.case === 'loginId')) continue
      subscriptions.delete(key)
      sub.writer.error(failure)
    }
    if (expired) return
    await retryAfter(signal, delay)
    delay = Math.min(delay * 2, 8000)
  }
}

// Serialize replacements so an older navigation can never win a race.
function subscriptionWriter(connectionId: string, request: AbortController) {
  let pending = false
  let writing = false
  return async function update() {
    pending = true
    if (writing) return
    writing = true
    // A view switch can remove and register several subscriptions in one render.
    await Promise.resolve()
    try {
      while (pending && !request.signal.aborted) {
        pending = false
        const views = Array.from(subscriptions, ([key, {source}]) => create(PageSubscriptionSchema, {key, source}))
        await api.setPageSubscriptions({connectionId, subscriptions: views}, {signal: request.signal})
      }
    } catch {
      request.abort()
    } finally {
      writing = false
    }
  }
}

export async function* watchPage<K extends Kind>(kind: K, value: Extract<Source, {case: K}>['value'], signal: AbortSignal): AsyncGenerator<Result<K>> {
  if (signal.aborted) return
  const key = String(++nextKey)
  const reader = new ReadableStream<Frame>({
    start(writer) {
      subscriptions.set(key, {source: {case: kind, value} as Source, writer})
      updateSubscriptions?.()
    },
  }).getReader()
  function stop() {
    if (subscriptions.delete(key)) {
      void reader.cancel().catch(() => {})
      updateSubscriptions?.()
    }
  }
  signal.addEventListener('abort', stop, {once: true})
  try {
    while (!signal.aborted) {
      const item = await reader.read()
      if (item.done || signal.aborted) return
      yield item.value.value as Result<K>
    }
  } finally {
    signal.removeEventListener('abort', stop)
    stop()
    reader.releaseLock()
  }
}
