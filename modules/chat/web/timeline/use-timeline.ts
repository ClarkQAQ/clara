import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from '../../../../web/src/shared/api/api'
import { type ChatMessage, type Event, type Turn, type MessageQueue, type MessageFeedback } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import { isActiveContextOperation } from './process/agent-execution'
import { updatePendingQuestions } from './plan/question-events'
import type { TimelineSubscriber } from './timeline-subscription'
import { waitForPage } from '../../../../web/src/shared/api/page-events'
import { retryAfter, watchWithHeartbeat } from '../../../../web/src/shared/api/stream'
import { type TimelineTitle, type FeedbackState, type ClaraReactionState, type Timeline, type ExecutionSnapshot, type TimelineRefresh, mergeMessageFeedback, mergeTurnFiles, mergeEvents, mergeContextOperations, isDraftEvent } from './timeline-state'

export function useTimeline(id: string, smooth: boolean, resident: boolean, subscribe: TimelineSubscriber,
  onTitle?: (id: string, value: TimelineTitle) => void, onFace?: (event?: Event) => void) {
  const [timeline, setTimeline] = useState<Timeline>({
    messages: [], turns: [], events: [], pendingQuestions: [], contextOperations: [], hasOlder: false, playbackEpoch: 0, connectionEpoch: 0, liveTurns: new Set(), liveMessages: new Set(),
    turnFiles: [], timelineRevision: 0n, retryTurnId: '', retryMessageId: '', feedbackUpdates: new Map(), recoveryPending: false, heartbeatRunning: false,
  })
  const [online, setOnline] = useState(true)
  const [missing, setMissing] = useState(false)
  const [paging, setPaging] = useState(false)
  const [failedPage, setFailedPage] = useState<{before: bigint; revision: bigint}>()
  const [reactions, setReactions] = useState<ReadonlyMap<string, ClaraReactionState>>(new Map())
  const [requestedRefresh, setRequestedRefresh] = useState<TimelineRefresh>()
  const pendingRefresh = useRef<TimelineRefresh>(undefined)
  const committedMessages = useRef(timeline.messages)
  const loading = useRef<AbortController>(undefined)
  const timelineRevision = useRef(0n)
  const updateTitle = useRef(onTitle)
  updateTitle.current = onTitle
  const faceEvents = useRef(onFace)
  faceEvents.current = onFace

  useLayoutEffect(() => {
    committedMessages.current = timeline.messages
  }, [timeline.messages])

  function markRecoveryPending() {
    if (!resident) setTimeline(previous => previous.recoveryPending ? previous : {...previous, recoveryPending: true})
  }

  function refreshTimeline() {
    markRecoveryPending()
    return new Promise<ExecutionSnapshot | undefined>(resolve => {
      pendingRefresh.current?.resolve()
      const request = {resolve}
      pendingRefresh.current = request
      setRequestedRefresh(request)
    })
  }

  useEffect(() => () => {
    pendingRefresh.current?.resolve()
    pendingRefresh.current = undefined
  }, [id])

  function mergeReactions(updates: ClaraReactionState[]) {
    if (!updates.length) return
    setReactions(previous => {
      let merged: Map<string, ClaraReactionState> | undefined
      for (const update of updates) {
        if (update.version <= timelineRevision.current) continue
        const current = (merged ?? previous).get(update.messageId)
        if (current && current.version >= update.version) continue
        merged ??= new Map(previous)
        merged.set(update.messageId, update)
      }
      return merged ?? previous
    })
  }

  function setFeedback(id: string, update: FeedbackState) {
    setTimeline(previous => {
      const current = previous.feedbackUpdates.get(id)
      if (current && current.feedbackRevision >= update.feedbackRevision) return previous
      const feedbackUpdates = new Map(previous.feedbackUpdates).set(id, update)
      const messages = previous.messages.map(message => message.id === id ? mergeMessageFeedback(message, update) : message)
      return {...previous, messages, feedbackUpdates}
    })
  }

  function historicalTurn(turn: Turn) {
    return !resident && turn.continueSequence ? {...turn, continueSequence: 0n} : turn
  }

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let cursor = 0n
    let snapshotCursor = 0n
    let snapshotStart = 0n
    let subscribed = false
    let queued: Event[] = []
    let flushTimer: number | undefined
    function finishRefresh(snapshot?: ExecutionSnapshot) {
      if (!requestedRefresh || pendingRefresh.current !== requestedRefresh) return
      pendingRefresh.current = undefined
      requestedRefresh.resolve(snapshot)
    }
    function flush() {
      window.clearTimeout(flushTimer)
      flushTimer = undefined
      if (!queued.length) return
      const batch = queued
      queued = []
      if (!signal.aborted) setTimeline(previous => ({...previous, events: mergeEvents(previous.events, batch)}))
    }
    let answer: AbortController | undefined
    let textFloor = 0n
    let reasoningFloor = 0n

    async function watchAnswer(after: bigint, request: AbortController) {
      const lifetime = request.signal
      while (!lifetime.aborted) {
        try {
          for await (const {event} of watchWithHeartbeat(signal => api.watchConversation({id, after, answerOnly: true}, {signal}), lifetime)) {
            if (lifetime.aborted) return
            if (!event || event.sequence <= after) continue
            after = event.sequence
            if (after <= snapshotCursor || after <= (event.kind === 'reasoning.preview' ? reasoningFloor : textFloor)) continue
            if (event.kind === 'reasoning.preview') {
              flush()
              setTimeline(previous => ({...previous, events: mergeEvents(previous.events.filter(item =>
                item.turnId !== event.turnId || item.kind !== 'reasoning.preview'), [event])}))
            } else {
              queued.push(event)
              if (smooth) flushTimer ??= window.setTimeout(flush, 33)
              else flush()
            }
          }
        } catch (reason) {
          const code = ConnectError.from(reason).code
          if ([Code.NotFound, Code.FailedPrecondition, Code.Unauthenticated, Code.PermissionDenied].includes(code)) return
        }
        await retryAfter(lifetime, 600)
      }
    }

    async function snapshot(live: boolean, newSubscription = false, cursorExpired = false, changedBatch?: string) {
      const value = await (resident
        ? api.getClaraTimeline({id, reactionsAfter: subscribed ? snapshotCursor : undefined}, {signal})
        : api.getTimeline({id}, {signal}))
      if (signal.aborted) return
      if ('titlePending' in value) updateTitle.current?.(id, value)
      const revision = value.timelineRevision
      const invalidated = timelineRevision.current !== revision
      if (invalidated) {
        timelineRevision.current = revision
        loading.current?.abort()
      }
      if ('reactions' in value) {
        if (invalidated) setReactions(new Map())
        mergeReactions(value.reactions)
      }
      const recovered = new Map<string, ChatMessage>()
      const first = value.messages[0]?.sequence
      const oldest = committedMessages.current[0]?.sequence
      async function recoverRange(after: bigint, before: bigint) {
        while (before > after + 1n) {
          const page = await (resident ? api.getClaraTimeline : api.getTimeline)({id, before, after}, {signal})
          if (signal.aborted || page.timelineRevision !== revision || !page.messages.length) break
          for (const message of page.messages) recovered.set(message.id, message)
          before = page.messages[0].sequence
        }
      }
      if (!invalidated && first !== undefined) {
        if ((cursorExpired || (resident && !subscribed)) && oldest !== undefined) {
          loading.current?.abort()
          await recoverRange(oldest - 1n, first)
        } else if (resident && changedBatch) {
          const affected = committedMessages.current.filter(message => message.sequence < first && message.sendKey === changedBatch)
          if (affected.length) await recoverRange(affected[0].sequence - 1n, affected.at(-1)!.sequence + 1n)
        }
      }
      if (signal.aborted) return
      setTimeline(previous => {
        const previousLast = previous.messages.at(-1)?.sequence
        const gap = invalidated || (value.hasOlder && first !== undefined && previousLast !== undefined && first > previousLast)
        const older = first !== undefined && !gap
          ? previous.messages.filter(item => item.sequence < first).map(message => {
            const fresh = recovered.get(message.id)
            return fresh ? mergeMessageFeedback(fresh, message) : message
          })
          : []
        const feedbackUpdates = resident && invalidated ? new Map<string, FeedbackState>() : previous.feedbackUpdates
        const previousByID = new Map(previous.messages.map(message => [message.id, message]))
        const messages = value.messages.map(message => mergeMessageFeedback(
          mergeMessageFeedback(message, previousByID.get(message.id)), feedbackUpdates.get(message.id)))
        const freshTurns = new Set(value.turns.map(turn => turn.id))
        const olderTurnIDs = new Set(older.map(message => message.turnId))
        const olderTurns = previous.turns.filter(turn => olderTurnIDs.has(turn.id) && !freshTurns.has(turn.id)).map(historicalTurn)
        const oldEvents = previous.events.filter(event => event.modelChange
          ? !gap && first !== undefined && event.modelChange.afterMessageSequence < first
          : olderTurnIDs.has(event.turnId) && !freshTurns.has(event.turnId) && !isDraftEvent(event))
        const oldOperations = first !== undefined && !gap
          ? previous.contextOperations.filter(operation => !isActiveContextOperation(operation) && operation.afterMessageSequence < first)
          : []
        const liveTurns = new Set<string>()
        if (live && smooth) {
          const known = new Set(previous.turns.map(turn => turn.id))
          for (const turn of value.turns) {
            if (!known.has(turn.id) || previous.liveTurns.has(turn.id)) liveTurns.add(turn.id)
          }
        }
        const liveMessages = new Set<string>()
        if (live && resident && !gap) {
          const known = new Set(previous.messages.map(message => message.id))
          for (const message of value.messages) {
            if (!known.has(message.id) || previous.liveMessages.has(message.id)) liveMessages.add(message.id)
          }
        }
        const queueAhead = !!(previous.queue && value.queue && previous.queue.version > value.queue.version)
        return {messages: [...older, ...messages], turns: [...value.turns, ...olderTurns], feedbackUpdates,
          events: mergeEvents([...oldEvents, ...previous.events.filter(item => isDraftEvent(item) && item.sequence > value.cursor)], value.process), hasOlder: older.length ? previous.hasOlder : value.hasOlder,
          pendingQuestions: 'pendingQuestions' in value ? value.pendingQuestions : [],
          promptSuggestion: 'promptSuggestion' in value ? value.promptSuggestion : undefined,
          contextOperations: mergeContextOperations(oldOperations, value.contextOperations),
          queue: queueAhead ? previous.queue : value.queue, planMode: 'planMode' in value && value.planMode,
          plan: 'plan' in value ? value.plan : undefined, pendingPlan: 'pendingPlan' in value ? value.pendingPlan : undefined,
          playbackEpoch: previous.playbackEpoch + (live && !invalidated ? 0 : 1), connectionEpoch: previous.connectionEpoch + (newSubscription ? 1 : 0),
          liveTurns, liveMessages, timelineRevision: revision,
          branchAfterMessageSequence: 'branchAfterMessageSequence' in value ? value.branchAfterMessageSequence : undefined,
          retryTurnId: 'retryTurnId' in value ? value.retryTurnId : '', retryMessageId: 'retryMessageId' in value ? value.retryMessageId : '',
          editableInput: 'editableInput' in value ? value.editableInput : undefined, recoveryPending: !resident && queueAhead,
          heartbeatRunning: 'heartbeatRunning' in value && value.heartbeatRunning,
          turnFiles: 'turnFiles' in value ? mergeTurnFiles(gap ? [] : previous.turnFiles, value.turnFiles) : []}
      })
      snapshotStart = first ?? 0n
      snapshotCursor = value.cursor
      if (!subscribed || cursorExpired || invalidated) cursor = snapshotCursor
      return value
    }
    async function watch() {
      let cursorExpired = false
      while (!signal.aborted) {
        let watching = false
        try {
          faceEvents.current?.()
          const current = await snapshot(cursorExpired, true, cursorExpired)
          if (signal.aborted) return
          finishRefresh(current)
          subscribed = true
          cursorExpired = false
          setOnline(true)
          watching = true
          let lastFaceSequence = snapshotCursor
          for await (const event of subscribe(id, cursor, signal)) {
            if (signal.aborted) continue
            if (typeof event === 'bigint') {
              answer?.abort()
              answer = new AbortController()
              void watchAnswer(event > snapshotCursor ? event : snapshotCursor, answer)
              continue
            }
            if (event.kind === 'state' || event.kind === 'message') answer?.abort()
            const clearsDraft = (event.kind === 'step' && event.text !== 'final') ||
              ['state', 'message', 'progress', 'resume', 'model.start'].includes(event.kind)
            const clearsPreview = ['state', 'message', 'reasoning.summary', 'reasoning.text', 'model.start', 'model.end', 'resume'].includes(event.kind)
            if (clearsDraft) textFloor = event.sequence
            if (clearsPreview) reasoningFloor = event.sequence
            if (event.kind === 'face.expression') {
              if (event.sequence <= lastFaceSequence) continue
              lastFaceSequence = event.sequence
              if (event.sequence > cursor) cursor = event.sequence
              faceEvents.current?.(event)
              continue
            }
            if (event.sequence <= cursor) continue
            cursor = event.sequence
            if (resident && event.kind === 'prompt.suggestion') continue
            if (resident && event.kind === 'message.reaction') {
              const update: Omit<ClaraReactionState, 'version'> = JSON.parse(event.text)
              mergeReactions([{...update, version: event.sequence}])
              continue
            }
            // Timeline snapshots cover the newest page, so feedback for older messages still needs to be replayed.
            if (event.kind === 'feedback') {
              const {id, feedback}: {id: string; feedback: MessageFeedback} = JSON.parse(event.text)
              setFeedback(id, {feedback, feedbackRevision: event.sequence})
              continue
            }
            // A newer snapshot may have overtaken this event without covering its older batch.
            if (event.sequence <= snapshotCursor) {
              if (resident && event.kind === 'message' && event.text && committedMessages.current.some(
                message => message.sequence < snapshotStart && message.sendKey === event.text,
              )) await snapshot(true, false, false, event.text)
              continue
            }
            flush()
            const metadata = event.kind === 'conversation.title' || event.kind === 'prompt.suggestion'
            if (metadata || (!resident && event.kind === 'tool.boundary') ||
              ['state', 'message', 'mode', 'queue', 'lock', 'plan.changed', 'context.operation', 'timeline.regenerated', 'timeline.cleared'].includes(event.kind)) {
              if (!metadata) markRecoveryPending()
              if (!resident || event.kind !== 'lock') await snapshot(true, false, false, event.kind === 'message' ? event.text : undefined)
            } else {
              setTimeline(previous => {
                const finished = event.kind === 'tool.result' && event.tool?.callSequence
                const events = clearsDraft || clearsPreview || finished ? previous.events.filter(item => item.turnId !== event.turnId || item.sequence > event.sequence ||
                  !((clearsDraft && item.kind === 'text.delta') || (clearsPreview && item.kind === 'reasoning.preview') ||
                  (finished && item.kind === 'tool.output' && item.tool?.callSequence === finished))) : previous.events
                return {...previous, events: mergeEvents(events, [event]), pendingQuestions: updatePendingQuestions(previous.pendingQuestions, event)}
              })
            }
          }
          if (!signal.aborted) setOnline(false)
        } catch (reason) {
          if (signal.aborted) return
          const code = ConnectError.from(reason).code
          if (watching && code === Code.FailedPrecondition) {
            flush()
            cursorExpired = true
            continue
          }
          setOnline(false)
          if (code === Code.NotFound) {
            setMissing(true)
            finishRefresh()
            return
          }
          if (code === Code.Unauthenticated || code === Code.PermissionDenied) {
            finishRefresh()
            return
          }
        } finally {
          answer?.abort()
          if (!signal.aborted) faceEvents.current?.()
        }
        flush()
        await retryAfter(signal, 600)
        await waitForPage(signal)
      }
    }
    void watch()
    return () => {
      controller.abort()
      answer?.abort()
      loading.current?.abort()
      window.clearTimeout(flushTimer)
    }
  }, [id, smooth, resident, subscribe, requestedRefresh])

  const oldestSequence = timeline.messages[0]?.sequence
  const historyLoadFailed = failedPage?.before === oldestSequence && failedPage?.revision === timeline.timelineRevision
  async function loadOlder(commitPage: (applyPage: () => void) => void) {
    const before = oldestSequence
    if (!timeline.hasOlder || before === undefined || loading.current) return
    const controller = new AbortController()
    loading.current = controller
    setPaging(true)
    setFailedPage(undefined)
    try {
      const value = await (resident ? api.getClaraTimeline : api.getTimeline)({id, before}, {signal: controller.signal})
      if (controller.signal.aborted || value.timelineRevision !== timelineRevision.current) return
      commitPage(() => {
        if ('reactions' in value) mergeReactions(value.reactions)
        setTimeline(previous => {
          if (previous.messages[0]?.sequence !== before) return previous
          const currentTurns = new Set(previous.turns.map(turn => turn.id))
          const older = value.messages.filter(item => item.sequence < before)
            .map(message => mergeMessageFeedback(message, previous.feedbackUpdates.get(message.id)))
          return {...previous, messages: [...older, ...previous.messages],
            turns: [...previous.turns, ...value.turns.filter(turn => !currentTurns.has(turn.id)).map(historicalTurn)],
            events: mergeEvents(value.process.filter(event => !isDraftEvent(event) &&
              !(event.kind === 'turn.user_stop' && currentTurns.has(event.turnId))), previous.events),
            contextOperations: mergeContextOperations(value.contextOperations, previous.contextOperations), hasOlder: older.length > 0 && value.hasOlder,
            turnFiles: 'turnFiles' in value ? mergeTurnFiles(value.turnFiles, previous.turnFiles) : []}
        })
      })
    } catch (reason) {
      if (!controller.signal.aborted) {
        setFailedPage({before, revision: timeline.timelineRevision})
        throw reason
      }
    } finally {
      loading.current = undefined
      setPaging(false)
    }
  }
  function setQueue(queue: MessageQueue) {
    setTimeline(previous => {
      if (previous.queue && previous.queue.version > queue.version) return previous
      const recoveryPending = previous.recoveryPending || (!resident && queue.version > (previous.queue?.version ?? 0n))
      return {...previous, queue, recoveryPending}
    })
    if (!resident && queue.version > (timeline.queue?.version ?? 0n)) void refreshTimeline()
  }
  return {...timeline, online, missing, paging, oldestSequence, historyLoadFailed, loadOlder, refreshTimeline, setFeedback, setQueue, reactions, mergeReactions}
}
