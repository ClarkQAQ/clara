import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { X } from 'lucide-react'
import { api } from './api'
import { TimelineSubscriptionCode, type Conversation, type ConversationActivity, type ConversationWorkspaceSidebarSettings, type Event } from './rpc/clara/v1/conversations_pb'
import type { SidebarState } from './rpc/clara/v1/preferences_pb'
import './conversation-activity.css'

type ReplyNotice = Pick<ConversationActivity, 'id' | 'latestReplySequence' | 'preview' | 'previewIsAttachment'>
type Workspace = {
  ready: boolean
  conversations: ReadonlyMap<string, Conversation>
  activities: ReadonlyMap<string, ConversationActivity>
  sidebar?: SidebarState
  sidebarSettings?: ConversationWorkspaceSidebarSettings
}

export type ConversationIndicator = 'queued' | 'running' | 'waiting_for_input' | 'unread'
export type TimelineSubscriber = (id: string, after: bigint, signal: AbortSignal) => AsyncIterable<Event>

async function* watchWithHeartbeat<T>(open: (signal: AbortSignal) => AsyncIterable<T>, lifetime: AbortSignal) {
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

function sameActivity(a: ConversationActivity, b: ConversationActivity) {
  return a.title === b.title && a.titlePending === b.titlePending && a.locked === b.locked && a.state === b.state &&
    a.readSequence === b.readSequence && a.latestReplySequence === b.latestReplySequence && a.preview === b.preview &&
    a.previewIsAttachment === b.previewIsAttachment
}

function timelineSubscription(id: string, after: bigint) {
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

export function useConversationWorkspace(currentChat: string) {
  const [workspace, setWorkspace] = useState<Workspace>(() => ({ready: false, conversations: new Map(), activities: new Map()}))
  const [notices, setNotices] = useState<ReplyNotice[]>([])
  const [foreground, setForeground] = useState(() => !document.hidden)
  const latest = useRef(workspace)
  const active = useRef(currentChat)
  const timeline = useRef<ReturnType<typeof timelineSubscription>>(undefined)
  const reopen = useRef<() => void>(undefined)

  const subscribeTimeline = useCallback<TimelineSubscriber>(async function* (id, after, signal) {
    if (signal.aborted) return
    const subscription = timelineSubscription(id, after)
    const reader = subscription.events.getReader()
    function unsubscribe() {
      if (timeline.current === subscription) {
        timeline.current = undefined
        reopen.current?.()
      }
      subscription.close()
    }
    timeline.current?.close()
    timeline.current = subscription
    reopen.current?.()
    signal.addEventListener('abort', unsubscribe, {once: true})
    try {
      while (!signal.aborted) {
        const event = await reader.read()
        if (event.done) return
        yield event.value
      }
    } finally {
      signal.removeEventListener('abort', unsubscribe)
      unsubscribe()
      reader.releaseLock()
    }
  }, [])

  useLayoutEffect(() => {
    active.current = currentChat
  }, [currentChat])

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    const observedReplies = new Map<string, bigint>()

    async function watch() {
      let delay = 500
      while (!signal.aborted) {
        const selected = timeline.current
        const request = new AbortController()
        const disconnect = () => request.abort()
        signal.addEventListener('abort', disconnect, {once: true})
        reopen.current = disconnect
        let failure: ConnectError | undefined
        function finishTimeline(error?: ConnectError) {
          if (selected && timeline.current === selected) {
            timeline.current = undefined
            selected.close(error)
          }
        }
        try {
          const payload = {conversationId: selected?.id, timelineAfter: selected?.after}
          for await (const {update} of watchWithHeartbeat(signal => api.watchConversationWorkspace(payload, {signal}), request.signal)) {
            if (request.signal.aborted) break
            delay = 500
            if (!update.case) continue
            if (update.case === 'timelineEvent') {
              if (selected && timeline.current === selected && !selected.push(update.value)) {
                finishTimeline(new ConnectError('The timeline needs to be reloaded', Code.Unavailable))
                disconnect()
              }
              continue
            }
            if (update.case === 'timelineError') {
              const code = update.value.code === TimelineSubscriptionCode.NOT_FOUND ? Code.NotFound
                : update.value.code === TimelineSubscriptionCode.CURSOR_EXPIRED ? Code.FailedPrecondition : Code.Unknown
              finishTimeline(new ConnectError('The timeline subscription cannot continue', code))
              continue
            }

            const previous = latest.current
            const snapshot = update.case === 'snapshot'
            const entries = update.case === 'snapshot' ? update.value.entries : update.value.upserts
            const conversations = snapshot ? new Map<string, Conversation>() : new Map(previous.conversations)
            const activities = snapshot ? new Map<string, ConversationActivity>() : new Map(previous.activities)
            const replies = new Map<string, ReplyNotice>()
            for (const entry of entries) {
              const {conversation, activity} = entry
              if (!conversation || !activity) continue
              conversations.set(conversation.id, conversation)
              const old = previous.activities.get(conversation.id)
              const item = old && old.readSequence > activity.readSequence ? {...activity, readSequence: old.readSequence} : activity
              activities.set(conversation.id, old && sameActivity(old, item) ? old : item)
              const observed = observedReplies.get(item.id) ?? 0n
              if (item.latestReplySequence > observed) {
                observedReplies.set(item.id, item.latestReplySequence)
                if (previous.ready && !item.locked && item.id !== active.current && item.latestReplySequence > item.readSequence) {
                  replies.set(item.id, item)
                }
              }
            }
            if (update.case === 'changes') {
              for (const id of update.value.removedIds) {
                conversations.delete(id)
                activities.delete(id)
                observedReplies.delete(id)
              }
            } else {
              for (const id of observedReplies.keys()) {
                if (!conversations.has(id)) observedReplies.delete(id)
              }
            }

            const next = {
              ready: true,
              conversations,
              activities,
              sidebar: update.value.sidebar ?? previous.sidebar,
              sidebarSettings: update.value.sidebarSettings ?? previous.sidebarSettings,
            }
            latest.current = next
            setWorkspace(next)
            setNotices(current => {
              const remaining = current.filter(notice => {
                const item = activities.get(notice.id)
                return item && !item.locked && notice.latestReplySequence === item.latestReplySequence &&
                  notice.latestReplySequence > item.readSequence && !replies.has(notice.id)
              })
              return remaining.length === current.length && !replies.size ? current : [...remaining, ...replies.values()].slice(-3)
            })
          }
        } catch (reason) {
          failure = ConnectError.from(reason)
        } finally {
          reopen.current = undefined
          signal.removeEventListener('abort', disconnect)
        }
        if (signal.aborted) return
        if (request.signal.aborted) continue
        finishTimeline(failure)
        if (failure?.code === Code.Unauthenticated || failure?.code === Code.PermissionDenied) return
        await retryAfter(signal, delay)
        delay = Math.min(delay * 2, 8000)
      }
    }

    function visibilityChanged() {
      setForeground(!document.hidden)
    }
    document.addEventListener('visibilitychange', visibilityChanged)
    void watch()
    return () => {
      controller.abort()
      timeline.current?.close()
      timeline.current = undefined
      document.removeEventListener('visibilitychange', visibilityChanged)
    }
  }, [])

  const markRead = useCallback((id: string, sequence: bigint) => {
    const controller = new AbortController()
    const {signal} = controller
    async function submit() {
      let delay = 500
      while (!signal.aborted && !document.hidden && active.current === id) {
        const activity = latest.current.activities.get(id)
        if (!activity || activity.latestReplySequence !== sequence || sequence <= activity.readSequence) return
        try {
          const result = await api.markConversationRead({id, throughMessageSequence: sequence}, {signal, timeoutMs: 8000})
          if (signal.aborted) return
          const previous = latest.current
          const item = previous.activities.get(id)
          if (item && item.readSequence < result.readSequence) {
            const activities = new Map(previous.activities).set(id, {...item, readSequence: result.readSequence})
            const next = {...previous, activities}
            latest.current = next
            setWorkspace(next)
          }
          setNotices(current => current.filter(notice => notice.id !== id || notice.latestReplySequence > result.readSequence))
          return
        } catch (reason) {
          if (signal.aborted || ![Code.Unknown, Code.DeadlineExceeded, Code.ResourceExhausted, Code.Internal, Code.Unavailable]
            .includes(ConnectError.from(reason).code)) return
        }
        await retryAfter(signal, delay)
        delay = Math.min(delay * 2, 8000)
      }
    }
    void submit()
    return () => controller.abort()
  }, [])

  function dismiss(id: string) {
    setNotices(current => current.filter(notice => notice.id !== id))
  }

  const conversations = useMemo(() => Array.from(workspace.conversations.values()).sort((a, b) => {
    if (a.pinned !== b.pinned) return a.pinned ? -1 : 1
    if (a.updatedAt !== b.updatedAt) return a.updatedAt > b.updatedAt ? -1 : 1
    return a.id < b.id ? -1 : a.id > b.id ? 1 : 0
  }), [workspace.conversations])
  return {...workspace, conversations, notices, foreground, markRead, dismiss, subscribeTimeline}
}

export function conversationIndicator(activity?: ConversationActivity): ConversationIndicator | undefined {
  if (activity?.state === 'stopping') return 'running'
  if (activity?.state === 'queued' || activity?.state === 'running' || activity?.state === 'waiting_for_input') return activity.state
  if (activity && activity.latestReplySequence > activity.readSequence) return 'unread'
}

export function ReplyNotices({ notices, conversations, open, dismiss }: {
  notices: ReplyNotice[]
  conversations: Conversation[]
  open: (id: string) => void
  dismiss: (id: string) => void
}) {
  return <section className="reply-notices" aria-label="回复提醒" aria-live="polite" aria-relevant="additions">
    {notices.map(notice => {
      const title = conversations.find(item => item.id === notice.id)?.title || '聊天有新回复'
      const preview = notice.previewIsAttachment ? '发送了文件' : notice.preview
      return <div className="reply-notice" key={notice.id + ':' + notice.latestReplySequence}>
        <button type="button" className="reply-notice-open" aria-label={'打开回复 ' + title} onClick={() => {
          dismiss(notice.id)
          open(notice.id)
        }}>
          <strong>{title}</strong>
          {preview && <span>{preview}</span>}
        </button>
        <button type="button" className="icon" aria-label={'关闭提醒 ' + title} onClick={() => dismiss(notice.id)}><X /></button>
      </div>
    })}
  </section>
}
