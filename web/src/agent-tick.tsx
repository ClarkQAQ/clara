import { useCallback, useEffect, useRef, useState, type RefObject } from 'react'
import { api } from './api'
import { formatAccountTime } from './account-time'
import { ChevronDown, ListFilter } from 'lucide-react'
import { PlusIcon } from './openai-icons'
import { SidebarMenu } from './sidebar-menu'
import { TooltipButton } from './tooltip'
import { ConfirmAction } from './dialog'
import { EditDialog, field, PanelStatus, RowActions, usePanel } from './panels'
import { usePreferences } from './preferences'
import type { AgentTickRun, ListAgentTicksResponse, TickSubscription } from './rpc/cloud/v1/integrations_pb'
import { useScrollContinuation } from './use-scroll-continuation'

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
      const cutoff = BigInt(Date.now() - 7 * 24 * 60 * 60 * 1000)
      const older = history.runs.slice(overlap + 1).filter(run => run.state === 'running' || activityTime(run) >= cutoff)
      return {...history, head, runs: [...head.runs, ...older]}
    }
  }
  return {head, runs: head.runs, nextBefore: head.nextBefore, loadedMore: false}
}

function LoadingRows({label, count = 3}: {label: string; count?: number}) {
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

function ActivityRuns({active, filter, hideScheduled}: {active: boolean; filter: string; hideScheduled: boolean}) {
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

function ActivityFollows({draft, setDraft, addFollow}: {
  draft: Partial<TickSubscription> | undefined
  setDraft: (draft?: Partial<TickSubscription>) => void
  addFollow: RefObject<HTMLButtonElement | null>
}) {
  const {timezone} = usePreferences()
  const follows = usePanel(signal => api.listTickSubscriptions({}, {signal}))
  const [removal, setRemoval] = useState<TickSubscription>()
  const refresh = follows.refresh

  useEffect(() => {
    const timer = window.setInterval(() => {
      if (!document.hidden) void refresh(true)
    }, 5000)
    return () => window.clearInterval(timer)
  }, [refresh])

  return <div className="tick-activity-scroll" tabIndex={0} role="region" aria-label="关注列表">
    <PanelStatus busy={false} error={follows.error} refresh={() => void refresh()} />
    {follows.busy && !follows.data && <LoadingRows label="正在加载关注" />}
    {follows.data && (follows.data.subscriptions.length ? <ul className="tick-list">
      {follows.data.subscriptions.map(item => <li key={item.id} className="tick-row tick-follow">
        <div><span>{item.target}</span>{item.lastCheckedAt > 0n && <small>上次查验 {formatAccountTime(item.lastCheckedAt, timezone)}</small>}</div>
        <RowActions label={'关注选项 ' + item.target} items={[
          {id: 'edit', label: '编辑', action: () => setDraft(item)},
          {id: 'delete', label: '取消关注', danger: true, action: () => setRemoval(item)},
        ]} />
      </li>)}
    </ul> : <p className="tick-activity-empty subtle">暂无关注</p>)}
    {draft && <EditDialog title={draft.id ? '编辑关注' : '添加关注'} close={() => setDraft(undefined)} save={async form => {
      await api.putTickSubscription({id: draft.id, target: field(form, 'target')})
      await refresh(true)
    }}>
      <label>主题或网址<input name="target" defaultValue={draft.target} required autoFocus /></label>
    </EditDialog>}
    {removal && <ConfirmAction action={{ title: '取消关注', description: `取消关注「${removal.target}」？`, label: '取消关注', danger: true,
      run: async () => {
        await api.deleteTickSubscription({id: removal.id})
        await refresh(true)
        requestAnimationFrame(() => addFollow.current?.focus())
      },
    }} close={() => setRemoval(undefined)} />}
  </div>
}

const views = [['activity', '活动'], ['follows', '关注']] as const

export function AgentTickPage() {
  const [view, setView] = useState<typeof views[number][0]>('activity')
  const [filter, setFilter] = useState('')
  const [hideScheduled, setHideScheduled] = useState(false)
  const [menu, setMenu] = useState<{kind: 'view' | 'filter'; anchor: HTMLButtonElement}>()
  const [draft, setDraft] = useState<Partial<TickSubscription>>()
  const addFollow = useRef<HTMLButtonElement>(null)
  const activity = view === 'activity'

  function toggleMenu(kind: 'view' | 'filter', anchor: HTMLButtonElement) {
    setMenu(menu?.kind === kind ? undefined : {kind, anchor})
  }

  function select(action: () => void) {
    action()
    menu?.anchor.focus({preventScroll: true})
    setMenu(undefined)
  }

  return <section className="tick-activity-body">
    <header className="tick-activity-heading">
      <button className="tick-view-trigger" type="button" aria-haspopup="menu" aria-expanded={menu?.kind === 'view'}
        onClick={event => toggleMenu('view', event.currentTarget)} onKeyDown={event => {
          if (event.key !== 'ArrowDown' || menu?.kind === 'view') return
          event.preventDefault()
          toggleMenu('view', event.currentTarget)
        }}>{activity ? '活动' : '关注'}<ChevronDown aria-hidden="true" /></button>
      {activity ? <TooltipButton key="filter" className="icon" label="筛选活动" aria-haspopup="menu" aria-expanded={menu?.kind === 'filter'}
        onClick={event => toggleMenu('filter', event.currentTarget)}><ListFilter /></TooltipButton> :
        <TooltipButton key="add" ref={addFollow} className="icon" label="添加关注" aria-haspopup="dialog" onClick={() => setDraft({})}>
          <PlusIcon aria-hidden="true" />
        </TooltipButton>}
      {menu?.kind === 'view' && <SidebarMenu label="切换视图" anchor={menu.anchor} compact close={() => setMenu(undefined)} items={views.map(([id, label]) => ({
        id, label, checked: view === id, action: () => select(() => setView(id)),
      }))} />}
      {menu?.kind === 'filter' && <SidebarMenu label="筛选活动" anchor={menu.anchor} align="end" close={() => setMenu(undefined)} items={[
        ...[['', '全部'], ['running', '进行中'], ['needs_attention', '需要处理'], ['completed', '已完成']].map(([id, label]) => ({
          id: id || 'all', label, checked: filter === id, action: () => select(() => setFilter(id)),
        })),
        {id: 'scheduled', label: '隐藏定时活动', separated: true, checkbox: true, checked: hideScheduled, action: () => select(() => setHideScheduled(!hideScheduled))},
      ]} />}
    </header>
    <ActivityRuns key={`${filter}:${hideScheduled}`} active={activity} filter={filter} hideScheduled={hideScheduled} />
    {!activity && <ActivityFollows draft={draft} setDraft={setDraft} addFollow={addFollow} />}
  </section>
}
