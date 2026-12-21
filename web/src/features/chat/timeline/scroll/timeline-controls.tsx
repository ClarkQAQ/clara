import { useEffect, useMemo, useState } from 'react'
import { Infinity as InfinityIcon, Lightbulb, ListEnd } from 'lucide-react'
import { isActiveContextOperation, type TurnActivity } from '../process/agent-execution'
import { TooltipButton } from '../../../../shared/ui/tooltip'
import { usePreferences } from '../../../../shared/preferences/preferences-context'
import { ArrowDownIcon, ChevronRightIcon } from '../../../../shared/ui/openai-icons'
import { type ContextOperation, type Turn } from '../../../../rpc/cloud/v1/conversations_pb'

function elapsedTime(milliseconds: number) {
  const seconds = Math.max(0, Math.floor(milliseconds / 1000))
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor(seconds / 60) % 60
  return [hours ? `${hours} 小时` : '', minutes ? `${minutes} 分钟` : '', `${seconds % 60} 秒`].filter(Boolean).join(' ')
}

function useElapsedTime(startedAt: bigint | number, finishedAt: bigint, running: boolean) {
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

const activityLabels: Record<TurnActivity, string> = {working: '运行中', sleeping: '休眠中', question: '等待回答'}
function TimelineTimer({startedAt, activity, persistent, planRunning, leaving}: {
  startedAt: number; activity: TurnActivity; persistent: boolean; planRunning: boolean; leaving: boolean
}) {
  const elapsed = useElapsedTime(startedAt, 0n, true)
  return <div className="timeline-timer" role="timer" data-activity={activity} aria-hidden={leaving || undefined}>
    <span className="timeline-timer-symbol" aria-hidden="true">
      {persistent ? <><InfinityIcon /><InfinityIcon /></> : <Lightbulb />}
    </span>
    {planRunning && activity === 'working' ? '正在实施计划' : activityLabels[activity]}
    {elapsed && <span>{elapsed}</span>}
  </div>
}

export function TimelineControls({away, activity, runtimeMode, planRunning = false, startedAt, personal, onJump, children}: {
  away: boolean; activity?: TurnActivity; runtimeMode?: string; planRunning?: boolean; startedAt?: number | bigint; personal?: boolean
  onJump: React.MouseEventHandler<HTMLButtonElement>
  children?: React.ReactNode
}) {
  const {reducedMotion} = usePreferences()
  const persistent = runtimeMode === 'persistent'
  const current = useMemo(() => activity && !personal && (persistent || planRunning)
    ? {activity, persistent, planRunning, startedAt: Number(startedAt ?? 0)} : undefined, [activity, personal, persistent, planRunning, startedAt])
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
    {away && <TooltipButton className="icon jump-latest" label={personal ? '回到底部' : '返回最新消息'}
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
  const duration = elapsed && '用时 ' + elapsed
  const status = turn.state === 'queued' ? '已加入队列'
    : turn.state === 'running' ? waitingForQuestion ? '等待回答' : '正在处理'
    : turn.state === 'stopping' ? '正在停止'
    : turn.state === 'stopped' ? '已停止'
    : turn.state === 'failed' ? turn.continueSequence ? '执行中断' : '执行失败'
    : turn.state === 'interrupted' ? '执行中断' : ''
  const label = userStopped && turn.state === 'stopped'
    ? elapsed ? '你已停止，已用时 ' + elapsed : '你已停止'
    : duration && status && turn.state !== 'running' ? duration + ' · ' + status : duration || status
  if (!label && !toggle) return null
  return <div className="turn-time">
    {toggle ? <button type="button" onClick={toggle} aria-expanded={expanded}>
      {label || '执行详情'}<ChevronRightIcon className="disclosure-chevron" />
    </button> : <span>{label}</span>}
  </div>
}

export function ContextOperationStatus({operation, retry}: {operation: Pick<ContextOperation, 'action' | 'state' | 'startedAt' | 'finishedAt'>; retry?: string}) {
  const active = isActiveContextOperation(operation)
  const folding = operation.action === 'fold'
  const action = folding ? '折叠' : '压缩'
  const elapsed = useElapsedTime(operation.startedAt, operation.finishedAt, active)
  const status = operation.state === 'running' ? '正在' + action + '上下文' + (folding ? '' : ' · 可能需要几分钟')
    : operation.state === 'stopping' ? '正在停止' + action + '上下文'
    : operation.state === 'completed' ? '上下文已' + action
    : operation.state === 'stopped' ? '已停止' + action + '上下文'
    : operation.state === 'interrupted' ? action + '上下文已中断'
    : action + '上下文失败'
  return <section className="agent-turn context-operation" data-action={operation.action} data-state={operation.state} aria-label={action + '上下文'}>
    {active && elapsed && <div className="turn-time">已处理 {elapsed}</div>}
    <div className="turn-process"><div className="turn-activity" role="status"><ListEnd aria-hidden="true" />
      <span className={operation.state === 'running' && !retry ? 'thinking-status' : undefined}>
        {operation.state === 'running' && retry ? `${action}上下文 · ${retry}` : status}
      </span></div></div>
  </section>
}
