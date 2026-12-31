import { t } from '../../../web/src/shared/i18n'
import { useCallback, useEffect, useRef, useState } from 'react'
import { isActiveTurn } from './timeline/process/agent-execution'
import type { Event, Turn } from '../../../web/src/rpc/cloud/v1/conversations_pb'
import type { ClaraFaceState, FaceReaction } from '@clara/personal-agent/web/face/clara-face'
import { faceExpressions } from '@clara/personal-agent/web/face/face-poses'

export function readFaceReaction(event: Event, now = Date.now()): FaceReaction | undefined {
  try {
    const value = JSON.parse(event.text)
    if (!value || !faceExpressions.includes(value.expression) || !Number.isSafeInteger(value.expires_at) || value.expires_at <= now) return
    return {expression: value.expression, expiresAt: Math.min(value.expires_at, now + 4000), key: String(event.sequence)}
  } catch {
    return
  }
}

export function useFaceFeedback(visible: boolean) {
  const [reaction, setReaction] = useState<FaceReaction>()
  const active = useRef(visible)
  active.current = visible

  const receive = useCallback((event?: Event) => {
    if (!event) {
      setReaction(undefined)
      return
    }
    if (!active.current || document.hidden) return
    const next = readFaceReaction(event)
    if (next) setReaction(next)
  }, [])

  const complete = useCallback((turn: string) => {
    if (!active.current || document.hidden) return
    setReaction(previous => previous && previous.expiresAt > Date.now() ? previous : {
      expression: 'happy', expiresAt: Date.now() + 2400, key: 'completed:' + turn,
    })
  }, [])

  useEffect(() => {
    if (!visible) {
      setReaction(undefined)
      return
    }
    const hide = () => { if (document.hidden) setReaction(undefined) }
    document.addEventListener('visibilitychange', hide)
    return () => document.removeEventListener('visibilitychange', hide)
  }, [visible])

  useEffect(() => {
    if (!reaction) return
    const timer = window.setTimeout(() => setReaction(previous => previous === reaction ? undefined : previous), Math.max(0, reaction.expiresAt - Date.now()))
    return () => window.clearTimeout(timer)
  }, [reaction])

  return {reaction, receive, complete}
}

export function useFaceCompletion(turns: Turn[], epoch: number, visible: boolean, complete: (turn: string) => void) {
  const previous = useRef<{epoch: number; turns: Map<string, string>}>(undefined)
  useEffect(() => {
    if (!visible || document.hidden) {
      previous.current = undefined
      return
    }
    if (previous.current?.epoch === epoch) {
      const finished = turns.find(turn => turn.state === 'completed' && isActiveTurn({state: previous.current!.turns.get(turn.id) ?? ''}))
      if (finished) complete(finished.id)
    }
    previous.current = {epoch, turns: new Map(turns.map(turn => [turn.id, turn.state]))}
  }, [turns, epoch, visible, complete])
}

export function conversationFaceState({online, paused, heartbeatRunning, organizing, running, turns, events, queued}: {
  online: boolean; paused: boolean; heartbeatRunning: boolean; organizing: boolean; running?: Turn; turns: Turn[]; events: Event[]; queued: boolean
}): ClaraFaceState {
  if (!online) return 'connecting'
  if (paused) return 'paused'
  if (heartbeatRunning) return 'working'
  if (running?.requiresConfirmation) return 'waiting'
  if (organizing) return 'organizing'
  if (running && running.state !== 'queued') {
    const progress = events.findLast(event => event.turnId === running.id &&
      ['tool', 'tool.call', 'tool.result', 'step', 'resume', 'task', 'plan', 'model.start'].includes(event.kind))
    if (progress?.kind === 'tool' || progress?.kind === 'tool.call' || progress?.kind === 'task') return 'working'
    return 'thinking'
  }
  const latest = turns.reduce<Turn | undefined>((found, turn) => !found || turn.startedAt > found.startedAt ? turn : found, undefined)
  if (latest?.requiresConfirmation) return 'waiting'
  if (running?.state === 'queued' || queued) return 'queued'
  if (latest?.state === 'failed' || latest?.state === 'interrupted') return 'error'
  return 'idle'
}

export const faceStatusLabels: Record<ClaraFaceState, string> = {
  get idle() { return t('chat.face.ready') },
  get queued() { return t('chat.face.pending') },
  get thinking() { return t('chat.face.thinking') },
  get working() { return t('chat.face.working') },
  get organizing() { return t('chat.activity.memory') },
  get waiting() { return t('chat.face.waiting') },
  get paused() { return t('common.state.paused') },
  get connecting() { return t('chat.face.reconnecting') },
  get error() { return t('chat.face.attention') },
}
