import { getLimits } from '../../../shared/api/limits'
import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../../../shared/api/api'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { PanelStatus } from '../../../shared/ui/forms/panels'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import type { AgentTickRun, ListAgentTicksResponse } from '../../../rpc/cloud/v1/integrations_pb'
import { useScrollContinuation } from '../../../shared/lib/use-scroll-continuation'

const states: Record<string, string> = {
  running: '执行中', discarded: '无更新', committed: '已提交', failed: '失败', interrupted: '已中断',
}

const reasons: Record<string, string> = {
  no_clues: '没有待查验的线索', no_sources: '未找到可核验的来源', no_changes: '原文没有变化', ignored: '已忽略',
  retained: '已留作参考', notified: '已生成通知', partial_source_failure: '部分来源未能读取',
  model_unavailable: '个人 Agent 的模型不可用', organization_failed: '个人 Agent 执行失败', execution_interrupted: '执行中断',
  personal_agent_unavailable: '当前套餐不含个人 Agent', research_failed: '查验失败',
  decision_failed: '无法生成处理决定', timeout: '执行超时', agent_paused: '个人 Agent 已暂停', paused: '个人 Agent 已暂停',
  subscription_changed: '关注已变更', notification_failed: '无法发送通知', server_restarted: '服务重启',
}

const deliveryStates: Record<string, string> = {
  pending: '待发送', sending: '发送中', delivered: '已送达', read: '已读', interrupted: '待核对', canceled: '已取消',
  failed: '投递失败', quote_unavailable: '引用失败', attachment_unavailable: '附件发送失败',
}

function durationLabel(value: bigint) {
  if (value === 0n) return '0 毫秒'
  if (value % 3600000n === 0n) return `${value / 3600000n} 小时`
  if (value % 60000n === 0n) return `${value / 60000n} 分钟`
  if (value >= 1000n) return `${new Intl.NumberFormat('zh-CN', {maximumFractionDigits: 1}).format(Number(value) / 1000)} 秒`
  return `${value} 毫秒`
}

function activityTime(run: AgentTickRun) {
  return run.startedAt > 0n ? run.startedAt : run.scheduledAt
}

function TickRun({run}: {run: AgentTickRun}) {
  const {timezone} = usePreferences()
  const duration = run.finishedAt - run.startedAt
  const summary = run.organizationSummary || reasons[run.organizationReason] || reasons[run.reason] || reasons[run.webReason]
  const deliveries = run.deliveries.length ? run.deliveries : run.notificationState
    ? [{messageId: run.id, channel: run.notificationChannel, state: run.notificationState}] : []
  return <li className="tick-run">
    <div className="tick-row">
      <div className="tick-run-time">
        <span>{formatAccountTime(activityTime(run), timezone)}</span>
        <small>{run.trigger === 'subscription' ? '关注' : '定时'}
          {run.checked > 0 ? ` · 查验 ${run.checked} 项` : ''}
          {run.finishedAt && run.startedAt ? ' · ' + durationLabel(duration < 0n ? 0n : duration) : ''}</small>
      </div>
      <span className={run.state === 'failed' ? 'danger' : 'tick-run-status'}>{states[run.state] ?? run.state}</span>
    </div>
    {summary && <p className="tick-run-summary">{summary}</p>}
    {!!run.findings.length && <ul className="tick-findings">
      {run.findings.map((finding, index) => <li key={`${finding.url}:${index}`}>
        {finding.url ? <a href={finding.url} target="_blank" rel="noreferrer">{finding.title || finding.url}</a> : <strong>{finding.title}</strong>}
        {finding.summary && <p>{finding.summary}</p>}
      </li>)}
    </ul>}
    {!!deliveries.length && <ul className="tick-deliveries" aria-label="消息投递">
      {deliveries.map(({messageId, channel, state}) => <li key={messageId}>
        {[channel === 'Web' ? '网页聊天' : channel, deliveryStates[state] ?? '状态未知'].filter(Boolean).join(' · ')}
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
  if (status.disabled) return {nextAt: 0n, state: status.running ? '已停用（本次执行中）' : '已停用'}
  if (status.running) return {nextAt: 0n, state: '执行中'}
  if (status.paused) return {nextAt: 0n, state: '已暂停'}
  return {nextAt: status.nextAt, state: status.nextAt ? '等待执行' : '未安排'}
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
    ['固定间隔', status && durationLabel(status.intervalMs)],
    ['下次执行', schedule && formatAccountTime(schedule.nextAt, timezone)],
    ['状态', schedule?.state],
  ]
  return <div className="tick-activity-view" hidden={!active}>
    {(status || !headFailed) && <dl className="tick-schedule" aria-label="心跳">
      {metadata.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value ?? <i aria-hidden="true" />}</dd></div>)}
    </dl>}
    <div className="tick-activity-scroll" tabIndex={0} role="region" aria-label="活动记录">
      <PanelStatus busy={false} error={headFailed ? '读取活动失败' : ''} refresh={() => void refreshHead(true)} />
      {!history && !headFailed && <LoadingRows label="正在加载活动" />}
      {history && (history.runs.length ? <ul className="tick-list" aria-label="运行记录">{history.runs.map(run => <TickRun key={run.id} run={run} />)}</ul> :
        <p className="tick-activity-empty subtle">{filter || hideScheduled ? '没有匹配的活动' : '暂无活动'}</p>)}
      {loadingMore && <LoadingRows label="正在加载更早的活动" count={1} />}
      {moreFailed && <PanelStatus busy={false} error="读取更早的活动失败" refresh={() => void loadMore()} />}
      {history?.nextBefore ? <div key={String(history.nextBefore)} ref={sentinel} className="tick-activity-sentinel" aria-hidden="true" /> : null}
    </div>
  </div>
}
