import { webTimeouts } from '../../../shared/api/timeouts'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { equals } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from '../../../shared/api/api'
import { ConversationActivitySchema, TimelineSubscriptionCode, type Conversation, type ConversationActivity, type ConversationWorkspaceSidebarSettings } from '../../../rpc/cloud/v1/conversations_pb'
import type { SidebarState } from '../../../rpc/cloud/v1/preferences_pb'
import './conversation-activity.css'
import { matchesItem, pendingItems, type PendingItem } from './pending-items'
import { type ReplyNotice } from './reply-notices'
import { timelineSubscription, type TimelineSubscriber, watchWithHeartbeat, retryAfter } from './timeline-subscription'

type Workspace = {
  ready: boolean
  conversations: ReadonlyMap<string, Conversation>
  activities: ReadonlyMap<string, ConversationActivity>
  sidebar?: SidebarState
  sidebarSettings?: ConversationWorkspaceSidebarSettings
}

export type ConversationIndicator = 'queued' | 'running' | 'waiting_for_input' | 'waiting_for_device' | 'unread'
function sameActivity(a: ConversationActivity, b: ConversationActivity) {
  return equals(ConversationActivitySchema, a, b)
}

export function useConversationWorkspace() {
  const [workspace, setWorkspace] = useState<Workspace>(() => ({ready: false, conversations: new Map(), activities: new Map()}))
  const [target, setTarget] = useState<PendingItem>()
  const [notices, setNotices] = useState<ReplyNotice[]>([])
  const [foreground, setForeground] = useState(() => !document.hidden)
  const latest = useRef(workspace)
  const active = useRef('')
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

  const setCurrentChat = useCallback((id: string) => {
    active.current = id
    if (id) setNotices(current => current.length ? current.filter(notice => notice.id !== id) : current)
  }, [])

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
              if (item.latestReplySequence > observed) observedReplies.set(item.id, item.latestReplySequence)
              if (!previous.ready || item.locked || conversation.archived || item.id === active.current) continue
              const prior = old ? pendingItems(old) : []
              const targets = pendingItems(item).filter(next => !prior.some(last => matchesItem(next, last)))
              const failedTurnId = item.failedTurnId && old?.failedTurnId !== item.failedTurnId ? item.failedTurnId : undefined
              const explicitReply = item.explicitReply && item.latestReplySequence > observed && item.latestReplySequence > item.readSequence
              if (targets.length || failedTurnId || explicitReply) replies.set(item.id, {...item, targets, failedTurnId, explicitReply})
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
              if (!current.length && !replies.size) return current
              // Coalesce by conversation without losing a second decision or failure
              // when another client resolves just the first item.
              const merged = new Map(current.map(notice => [notice.id, notice]))
              for (const [id, reply] of replies) {
                const prior = merged.get(id)
                merged.set(id, prior ? {
                  ...reply,
                  targets: [...prior.targets, ...reply.targets],
                  failedTurnId: reply.failedTurnId ?? prior.failedTurnId,
                  explicitReply: reply.explicitReply || prior.explicitReply && reply.latestReplySequence === prior.latestReplySequence,
                } : reply)
              }
              const remaining: ReplyNotice[] = []
              for (const notice of merged.values()) {
                const item = activities.get(notice.id)
                if (!item || item.locked || conversations.get(notice.id)?.archived) continue
                const pending = pendingItems(item)
                const targets = notice.targets.filter(target => pending.some(next => matchesItem(target, next)))
                const failedTurnId = notice.failedTurnId === item.failedTurnId ? notice.failedTurnId : undefined
                const explicitReply = notice.explicitReply && notice.latestReplySequence === item.latestReplySequence && item.latestReplySequence > item.readSequence
                if (targets.length || failedTurnId || explicitReply) remaining.push({...notice, targets, failedTurnId, explicitReply})
              }
              return remaining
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
          const result = await api.markConversationRead({id, throughMessageSequence: sequence}, {signal, timeoutMs: webTimeouts.http_timeout})
          if (signal.aborted) return
          const previous = latest.current
          const item = previous.activities.get(id)
          if (item && item.readSequence < result.readSequence) {
            const activities = new Map(previous.activities).set(id, {...item, readSequence: result.readSequence})
            const next = {...previous, activities}
            latest.current = next
            setWorkspace(next)
          }
          setNotices(current => current.filter(notice => notice.id !== id || notice.targets.length > 0 || notice.failedTurnId || notice.latestReplySequence > result.readSequence))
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
    setNotices(current => id ? current.filter(notice => notice.id !== id) : [])
  }

  const conversations = useMemo(() => Array.from(workspace.conversations.values()).sort((a, b) => {
    if (a.pinned !== b.pinned) return a.pinned ? -1 : 1
    if (a.updatedAt !== b.updatedAt) return a.updatedAt > b.updatedAt ? -1 : 1
    return a.id < b.id ? -1 : a.id > b.id ? 1 : 0
  }), [workspace.conversations])
  return {...workspace, conversations, notices, target, setTarget, foreground, markRead, dismiss, subscribeTimeline, setCurrentChat}
}

export function conversationIndicator(activity?: ConversationActivity): ConversationIndicator | undefined {
  if (activity?.state === 'stopping') return 'running'
  if (activity?.state === 'queued' || activity?.state === 'running' || activity?.state === 'waiting_for_device' || activity?.state === 'waiting_for_input') return activity.state
  if (activity && activity.latestReplySequence > activity.readSequence) return 'unread'
}
