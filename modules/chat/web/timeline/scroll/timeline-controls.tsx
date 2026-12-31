import { t } from '../../../../../web/src/shared/i18n'
import { useEffect, useMemo, useState } from 'react'
import { Infinity as InfinityIcon, Lightbulb, ListEnd } from 'lucide-react'
import { isActiveContextOperation, type TurnActivity } from '../process/agent-execution'
import { TooltipButton } from '../../../../../web/src/shared/ui/tooltip'
import { usePreferences } from '../../../../../web/src/shared/preferences/preferences-context'
import { ArrowDownIcon, ChevronRightIcon } from '../../../../../web/src/shared/ui/openai-icons'
import { type ContextOperation, type ConversationPlan, type Turn } from '../../../../../web/src/rpc/cloud/v1/conversations_pb'

export function elapsedTime(milliseconds: number) {
  const seconds = Math.max(0, Math.floor(milliseconds / 1000))
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor(seconds / 60) % 60
  return [hours ? t('chat.time.hours', { amount: hours }) : '', minutes ? t('chat.time.minutes', { amount: minutes }) : '', t('chat.time.seconds', { amount: seconds % 60 })].filter(Boolean).join(' ')
}

export function useElapsedTime(startedAt: bigint | number, finishedAt: bigint, running: boolean) {
  const [now, setNow] = useState(Date.now)
  const ticking = running && !!startedAt
  useEffect(() => {
    if (!ticking) return
    let timer: number
    function tick() {
      const time = Date.now()
      setNow(time)
      timer = window.setTimeout(tick, 1000 - (time - Number(startedAt)) % 1000)
    }
    tick()
    return () => window.clearTimeout(timer)
  }, [ticking, startedAt])
  return startedAt && (finishedAt || ticking)
    ? elapsedTime(Number(finishedAt || now) - Number(startedAt))
    : ''
}

const activityLabels = {working: 'common.state.running', sleeping: 'chat.activity.sleeping', question: 'chat.sidebar.waiting'} as const
function TimelineTimer({startedAt, activity, persistent, plan, leaving}: {
  startedAt: number; activity: TurnActivity; persistent: boolean; plan?: ConversationPlan; leaving: boolean
}) {
  const paused = plan?.runningSince === 0n && plan.durationMs !== undefined
  const live = useElapsedTime(startedAt, 0n, !paused)
  const elapsed = paused ? elapsedTime(Number(plan.durationMs)) : live
  return <div className="timeline-timer" role="timer" data-activity={activity} aria-hidden={leaving || undefined}>
    <span className="timeline-timer-symbol" aria-hidden="true">
      {persistent ? <><InfinityIcon /><InfinityIcon /></> : <Lightbulb />}
    </span>
    {plan && activity === 'working' ? t('chat.activity.implementing') : t(activityLabels[activity])}
    {elapsed && <span>{elapsed}</span>}
  </div>
}

export function TimelineControls({away, activity, runtimeMode, plan, startedAt, personal, onJump, children}: {
  away: boolean; activity?: TurnActivity; runtimeMode?: string; plan?: ConversationPlan; startedAt?: number | bigint; personal?: boolean
  onJump: React.MouseEventHandler<HTMLButtonElement>
  children?: React.ReactNode
}) {
  const {reducedMotion} = usePreferences()
  const persistent = runtimeMode === 'persistent'
  const current = useMemo(() => {
    if (!activity || personal || (!persistent && !plan)) return
    const start = plan?.runningSince ? plan.runningSince - (plan.durationMs ?? 0n) : startedAt
    return {activity, persistent, plan, startedAt: Number(start ?? 0)}
  }, [activity, personal, persistent, plan, startedAt])
  const [previous, setPrevious] = useState(current)
  useEffect(() => {
    if (current || reducedMotion) {
      setPrevious(current)
      return
    }
    if (!previous) return
    const timer = window.setTimeout(() => setPrevious(undefined), 120)
    return () => window.clearTimeout(timer)
  }, [current, previous, reducedMotion])
  const timer = current ?? (reducedMotion ? undefined : previous)
  if (!away && !timer && !children) return null
  return <div className="timeline-controls">
    {away && <TooltipButton className="icon jump-latest" label={personal ? t('chat.navigation.bottom') : t('chat.navigation.latest')}
      side="above" data-working={activity === 'working'} onClick={onJump}>
      <ArrowDownIcon />
      <span className="jump-dots" aria-hidden="true"><i /><i /><i /></span>
    </TooltipButton>}
    {timer && <TimelineTimer key={timer.startedAt} {...timer} leaving={!current} />}
    {children}
  </div>
}

export function TurnTime({ turn, expanded, toggle, waitingForQuestion, userStopped }: {
  turn: Turn; expanded?: boolean; toggle?: () => void; waitingForQuestion?: boolean; userStopped?: boolean
}) {
  const elapsed = useElapsedTime(turn.startedAt, turn.finishedAt, (turn.state === 'running' && !waitingForQuestion) || turn.state === 'stopping')
  const duration = elapsed && t('chat.time.elapsed', { elapsed })
  const status = turn.state === 'queued' ? t('chat.state.enqueued')
    : turn.state === 'running' ? waitingForQuestion ? t('chat.sidebar.waiting') : t('chat.state.processing')
    : turn.state === 'stopping' ? t('chat.activity.stopping')
    : turn.state === 'stopped' ? t('common.state.stopped')
    : turn.state === 'failed' ? turn.continueSequence ? t('chat.state.interrupted') : t('chat.state.failed')
    : turn.state === 'interrupted' ? t('chat.state.interrupted') : ''
  const label = userStopped && turn.state === 'stopped'
    ? elapsed ? t('chat.time.stopped', { elapsed }) : t('chat.state.stopped')
    : duration && status && turn.state !== 'running' ? duration + ' · ' + status : duration || status
  if (!label && !toggle) return null
  return <div className="turn-time">
    {toggle ? <button type="button" onClick={toggle} aria-expanded={expanded}>
      {label || t('chat.state.details')}<ChevronRightIcon className="disclosure-chevron" />
    </button> : <span>{label}</span>}
  </div>
}

export function ContextOperationStatus({operation, retry}: {operation: Pick<ContextOperation, 'action' | 'state' | 'startedAt' | 'finishedAt'>; retry?: string}) {
  const active = isActiveContextOperation(operation)
  const folding = operation.action === 'fold'
  const action = t(folding ? 'chat.fold.title' : 'chat.compact.title')
  const elapsed = useElapsedTime(operation.startedAt, operation.finishedAt, active)
  const status = operation.state === 'running' ? t(folding ? 'chat.fold.running' : 'chat.compact.running')
    : operation.state === 'stopping' ? t(folding ? 'chat.fold.stopping' : 'chat.compact.stopping')
    : operation.state === 'completed' ? t(folding ? 'chat.fold.completed' : 'chat.compact.completed')
    : operation.state === 'stopped' ? t(folding ? 'chat.fold.stopped' : 'chat.compact.stopped')
    : operation.state === 'interrupted' ? t(folding ? 'chat.fold.interrupted' : 'chat.compact.interrupted')
    : t(folding ? 'chat.fold.failed' : 'chat.compact.failed')
  return <section className="agent-turn context-operation" data-action={operation.action} data-state={operation.state} aria-label={action}>
    {active && elapsed && <div className="turn-time">{t('chat.time.processed', { elapsed })}</div>}
    <div className="turn-process"><div className="turn-activity" role="status"><ListEnd aria-hidden="true" />
      <span className={operation.state === 'running' && !retry ? 'thinking-status' : undefined}>
        {operation.state === 'running' && retry ? t('chat.operation.retry', { action, retry }) : status}
      </span></div></div>
  </section>
}
