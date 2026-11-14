import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { X } from 'lucide-react'
import { api } from './api'
import type { Conversation, ConversationActivity } from './rpc/clara/v1/conversations_pb'
import './conversation-activity.css'

type ReplyNotice = Pick<ConversationActivity, 'id' | 'latestReplySequence' | 'preview'>
export type ConversationIndicator = 'queued' | 'running' | 'waiting_for_input' | 'unread'

export function useConversationActivity(currentChat: string, conversations: Conversation[], refreshConversations: () => Promise<void>) {
  const [activities, setActivities] = useState<ReadonlyMap<string, ConversationActivity>>(new Map())
  const [notices, setNotices] = useState<ReplyNotice[]>([])
  const [foreground, setForeground] = useState(() => !document.hidden)
  const latest = useRef<ReadonlyMap<string, ConversationActivity>>(new Map())
  const read = useRef(new Map<string, bigint>())
  const marking = useRef(new Map<string, bigint>())
  const retryRead = useRef(new Set<string>())
  const active = useRef(currentChat)
  const listed = useRef(new Map<string, Conversation>())
  const refresh = useRef(refreshConversations)
  const lifecycle = useRef<AbortController>(null)

  useLayoutEffect(() => {
    active.current = currentChat
    refresh.current = refreshConversations
  }, [currentChat, refreshConversations])

  useLayoutEffect(() => {
    listed.current = new Map(conversations.map(item => [item.id, item]))
  }, [conversations])

  useEffect(() => {
    const controller = new AbortController()
    lifecycle.current = controller
    const { signal } = controller
    let timer: number | undefined
    let pending = false
    let refreshing = false
    let initialized = false
    const observedReplies = new Map<string, bigint>()

    async function poll() {
      window.clearTimeout(timer)
      if (pending || signal.aborted || document.hidden) return
      pending = true
      try {
        const result = await api.listConversationActivity({}, { signal, timeoutMs: 8000 })
        if (signal.aborted || document.hidden) return
        const previous = latest.current
        const next = new Map<string, ConversationActivity>()
        const replies: ReplyNotice[] = []
        let metadataChanged = listed.current.size !== result.activities.length
        let changed = previous.size !== result.activities.length
        for (const value of result.activities) {
          const conversation = listed.current.get(value.id)
          if (!conversation || conversation.locked !== value.locked ||
              (value.title && conversation.title !== value.title)) metadataChanged = true
          const localRead = read.current.get(value.id) ?? 0n
          const item = value.readSequence < localRead ? { ...value, readSequence: localRead } : value
          const old = previous.get(item.id)
          if (old && old.title === item.title && old.titlePending === item.titlePending && old.locked === item.locked && old.state === item.state &&
              old.readSequence === item.readSequence && old.latestReplySequence === item.latestReplySequence &&
              old.preview === item.preview && !(item.id === active.current && retryRead.current.delete(item.id))) {
            next.set(item.id, old)
            continue
          }
          changed = true
          next.set(item.id, item)
          const observed = observedReplies.get(item.id) ?? 0n
          if (initialized && item.id !== active.current &&
              item.latestReplySequence > item.readSequence && item.latestReplySequence > observed) {
            replies.push(item)
          }
          if (item.latestReplySequence > observed) observedReplies.set(item.id, item.latestReplySequence)
        }
        initialized = true
        if (metadataChanged && !refreshing) {
          refreshing = true
          void refresh.current().catch(() => {}).finally(() => { refreshing = false })
        }
        if (!changed) return
        latest.current = next
        setActivities(next)
        setNotices(current => {
          const remaining = current.filter(notice => {
            const item = next.get(notice.id)
            return item && notice.latestReplySequence > item.readSequence &&
              !replies.some(reply => reply.id === notice.id)
          })
          return remaining.length === current.length && !replies.length ? current : [...remaining, ...replies].slice(-3)
        })
      } catch {
        // The next poll can recover a transient connection failure.
      } finally {
        pending = false
        if (!signal.aborted && !document.hidden) timer = window.setTimeout(poll, 1000)
      }
    }

    function visibilityChanged() {
      setForeground(!document.hidden)
      if (document.hidden) window.clearTimeout(timer)
      else void poll()
    }
    document.addEventListener('visibilitychange', visibilityChanged)
    void poll()
    return () => {
      controller.abort()
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', visibilityChanged)
    }
  }, [])

  const markRead = useCallback((id: string, sequence: bigint) => {
    const signal = lifecycle.current?.signal
    if (!signal || signal.aborted || document.hidden || active.current !== id ||
        sequence <= (marking.current.get(id) ?? 0n) || sequence <= (read.current.get(id) ?? 0n)) return
    retryRead.current.delete(id)
    marking.current.set(id, sequence)
    void api.markConversationRead({ id, throughMessageSequence: sequence }, { signal, timeoutMs: 8000 })
      .then(result => {
        if (signal.aborted || result.readSequence <= (read.current.get(id) ?? 0n)) return
        read.current.set(id, result.readSequence)
        const item = latest.current.get(id)
        if (item && item.readSequence < result.readSequence) {
          const next = new Map(latest.current)
          next.set(id, { ...item, readSequence: result.readSequence })
          latest.current = next
          setActivities(next)
        }
        setNotices(current => current.filter(notice => notice.id !== id || notice.latestReplySequence > result.readSequence))
      }).catch(() => {
        if (!signal.aborted) retryRead.current.add(id)
      }).finally(() => {
        if (marking.current.get(id) === sequence) marking.current.delete(id)
      })
  }, [])

  function dismiss(id: string) {
    setNotices(current => current.filter(notice => notice.id !== id))
  }

  return { activities, notices, foreground, markRead, dismiss }
}

export function conversationIndicator(activity?: ConversationActivity): ConversationIndicator | undefined {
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
      return <div className="reply-notice" key={notice.id + ':' + notice.latestReplySequence}>
        <button type="button" className="reply-notice-open" aria-label={'打开回复 ' + title} onClick={() => {
          dismiss(notice.id)
          open(notice.id)
        }}>
          <strong>{title}</strong>
          {notice.preview && <span>{notice.preview}</span>}
        </button>
        <button type="button" className="icon" aria-label={'关闭提醒 ' + title} onClick={() => dismiss(notice.id)}><X /></button>
      </div>
    })}
  </section>
}
