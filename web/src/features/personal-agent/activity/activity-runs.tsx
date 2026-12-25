import { locale, t } from '../../../shared/i18n'
import { getLimits } from '../../../shared/api/limits'
import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../../../shared/api/api'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { PanelStatus } from '../../../shared/ui/forms/panels'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import type { AgentTickRun, ListAgentTicksResponse } from '../../../rpc/cloud/v1/integrations_pb'
import { useScrollContinuation } from '../../../shared/lib/use-scroll-continuation'

const states: Record<string, string> = {
  get running() { return t('personal.activity.running') },
  get discarded() { return t('personal.activity.noUpdates') },
  get committed() { return t('personal.activity.submitted') },
  get failed() { return t('common.state.failed') },
  get interrupted() { return t('common.state.interrupted') },
}

const reasons: Record<string, string> = {
  get foreground_input() { return t('chat.tick.foreground') },
  get no_new_messages() { return t('chat.tick.unchanged') },
  get model_unavailable() { return t('personal.activity.unavailable') },
  get organization_failed() { return t('personal.activity.failed') },
  get execution_interrupted() { return t('chat.state.interrupted') },
  get personal_agent_unavailable() { return t('chat.planRequired') },
  get timeout() { return t('personal.activity.timeout') },
  get paused() { return t('personal.activity.paused') },
  get server_restarted() { return t('personal.activity.restarted') },
}

const deliveryStates: Record<string, string> = {
  get pending() { return t('chat.delivery.pending') },
  get sending() { return t('chat.delivery.sending') },
  get confirmed() { return t('chat.delivery.confirmed') },
  get delivered() { return t('chat.delivery.delivered') },
  get read() { return t('chat.delivery.read') },
  get interrupted() { return t('chat.delivery.check') },
  get canceled() { return t('chat.state.canceled') },
  get failed() { return t('personal.activity.deliveryFailed') },
  get quote_unavailable() { return t('chat.delivery.quoteFailed') },
  get attachment_unavailable() { return t('chat.delivery.attachmentFailed') },
}

function durationLabel(value: bigint) {
  if (value === 0n) return t('personal.activity.zero')
  if (value % 3600000n === 0n) return t('chat.time.hours', { amount: value / 3600000n })
  if (value % 60000n === 0n) return t('chat.time.minutes', { amount: value / 60000n })
  if (value >= 1000n) return t('chat.time.seconds', { amount: new Intl.NumberFormat(locale(), {maximumFractionDigits: 1}).format(Number(value) / 1000) })
  return t('chat.time.milliseconds', { amount: value })
}

function activityTime(run: AgentTickRun) {
  return run.startedAt > 0n ? run.startedAt : run.scheduledAt
}

function TickRun({run}: {run: AgentTickRun}) {
  const {timezone} = usePreferences()
  const duration = run.finishedAt - run.startedAt
  const summary = run.organizationSummary || reasons[run.organizationReason] || reasons[run.reason]
  const {deliveries} = run
  return <li className="tick-run">
    <div className="tick-row">
      <div className="tick-run-time">
        <span>{formatAccountTime(activityTime(run), timezone)}</span>
        <small>{run.trigger === 'subscription' ? t('personal.activity.following') : t('personal.activity.scheduled')}
          {run.checked > 0 ? t('personal.activity.checked', { count: run.checked }) : ''}
          {run.finishedAt && run.startedAt ? ' · ' + durationLabel(duration < 0n ? 0n : duration) : ''}</small>
      </div>
      <span className={run.state === 'failed' ? 'danger' : 'tick-run-status'}>{states[run.state] ?? run.state}</span>
    </div>
    {summary && <p className="tick-run-summary">{summary}</p>}
    {!!deliveries.length && <ul className="tick-deliveries" aria-label={t('personal.activity.delivery')}>
      {deliveries.map(({messageId, channel, state}) => <li key={messageId}>
        {[channel === 'Web' ? t('personal.activity.web') : channel, deliveryStates[state] ?? t('personal.activity.unknown')].filter(Boolean).join(' · ')}
      </li>)}
    </ul>}
  </li>
}

type ActivityHistory = {
  head: ListAgentTicksResponse
  runs: AgentTickRun[]
  nextBefore: bigint
  loadedMore: boolean
}

function mergeHead(history: ActivityHistory | undefined, head: ListAgentTicksResponse): ActivityHistory {
  if (history?.loadedMore && head.nextBefore) {
    const headIDs = new Set(head.runs.map(run => run.id))
    const overlap = history.runs.findLastIndex(run => headIDs.has(run.id))
    if (overlap !== -1) {
      const cutoff = BigInt(Date.now() - getLimits().tick_retention)
      const older = history.runs.slice(overlap + 1).filter(run => run.state === 'running' || activityTime(run) >= cutoff)
      return {...history, head, runs: [...head.runs, ...older]}
    }
  }
  return {head, runs: head.runs, nextBefore: head.nextBefore, loadedMore: false}
}

export function LoadingRows({label, count = 3}: {label: string; count?: number}) {
  return <div className="tick-loading" role="status" aria-label={label}>
    {Array.from({length: count}, (_, index) => <div className="tick-loading-row" key={index} aria-hidden="true"><i /><i /></div>)}
  </div>
}

export function tickSchedule(status: ListAgentTicksResponse) {
  if (status.disabled) return {nextAt: 0n, state: status.running ? t('personal.activity.disabledRunning') : t('personal.activity.disabled')}
  if (status.running) return {nextAt: 0n, state: t('personal.activity.running')}
  if (status.paused) return {nextAt: 0n, state: t('common.state.paused')}
  return {nextAt: status.nextAt, state: status.nextAt ? t('personal.activity.waiting') : t('common.unscheduled')}
}

export function ActivityRuns({active, filter, hideScheduled}: {active: boolean; filter: string; hideScheduled: boolean}) {
  const {timezone} = usePreferences()
  const [history, setHistory] = useState<ActivityHistory>()
  const [headFailed, setHeadFailed] = useState(false)
  const [failedBefore, setFailedBefore] = useState<bigint>()
  const [loadingMore, setLoadingMore] = useState(false)
  const headRequest = useRef<AbortController>(null)
  const moreRequest = useRef<AbortController>(null)

  const refreshHead = useCallback(async (retry = false) => {
    if (headRequest.current) return
    const request = new AbortController()
    headRequest.current = request
    if (retry) setHeadFailed(false)
    try {
      const head = await api.listAgentTicks({status: filter, hideScheduled}, {signal: request.signal})
      if (request.signal.aborted) return
      setHistory(current => mergeHead(current, head))
      setHeadFailed(false)
    } catch {
      if (!request.signal.aborted) setHeadFailed(true)
    } finally {
      if (headRequest.current === request) headRequest.current = null
    }
  }, [filter, hideScheduled])

  useEffect(() => {
    if (!active) return
    function poll() {
      if (!document.hidden) void refreshHead()
    }
    poll()
    const timer = window.setInterval(poll, 5000)
    document.addEventListener('visibilitychange', poll)
    return () => {
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', poll)
      headRequest.current?.abort()
      headRequest.current = null
    }
  }, [active, refreshHead])
  useEffect(() => () => moreRequest.current?.abort(), [])

  async function loadMore() {
    const before = history?.nextBefore
    if (!active || !before || moreRequest.current) return
    const request = new AbortController()
    moreRequest.current = request
    setFailedBefore(undefined)
    setLoadingMore(true)
    try {
      const page = await api.listAgentTicks({before, status: filter, hideScheduled}, {signal: request.signal})
      if (request.signal.aborted) return
      setHistory(current => {
        if (!current || current.nextBefore !== before) return current
        const known = new Set(current.runs.map(run => run.id))
        return {...current, runs: [...current.runs, ...page.runs.filter(run => !known.has(run.id))], nextBefore: page.nextBefore, loadedMore: true}
      })
    } catch {
      if (!request.signal.aborted) setFailedBefore(before)
    } finally {
      moreRequest.current = null
      if (!request.signal.aborted) setLoadingMore(false)
    }
  }

  const moreFailed = !!history?.nextBefore && history.nextBefore === failedBefore
  const sentinel = useScrollContinuation(active && !!history?.nextBefore && !loadingMore && !moreFailed, loadMore)
  const status = history?.head
  const schedule = status && tickSchedule(status)
  const metadata = [
    [t('personal.activity.interval'), status && durationLabel(status.intervalMs)],
    [t('personal.activity.next'), schedule && formatAccountTime(schedule.nextAt, timezone)],
    [t('common.status'), schedule?.state],
  ]
  return <div className="tick-activity-view" hidden={!active}>
    {(status || !headFailed) && <dl className="tick-schedule" aria-label={t('personal.activity.tick')}>
      {metadata.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value ?? <i aria-hidden="true" />}</dd></div>)}
    </dl>}
    <div className="tick-activity-scroll" tabIndex={0} role="region" aria-label={t('personal.activity.history')}>
      <PanelStatus busy={false} error={headFailed ? t('personal.activity.loadError') : ''} refresh={() => void refreshHead(true)} />
      {!history && !headFailed && <LoadingRows label={t('personal.activity.loading')} />}
      {history && (history.runs.length ? <ul className="tick-list" aria-label={t('personal.activity.runs')}>{history.runs.map(run => <TickRun key={run.id} run={run} />)}</ul> :
        <p className="tick-activity-empty subtle">{filter || hideScheduled ? t('personal.activity.noMatch') : t('personal.activity.empty')}</p>)}
      {loadingMore && <LoadingRows label={t('personal.activity.earlier')} count={1} />}
      {moreFailed && <PanelStatus busy={false} error={t('personal.activity.earlierFailed')} refresh={() => void loadMore()} />}
      {history?.nextBefore ? <div key={String(history.nextBefore)} ref={sentinel} className="tick-activity-sentinel" aria-hidden="true" /> : null}
    </div>
  </div>
}
