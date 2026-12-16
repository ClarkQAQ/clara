import { useEffect, useState, type Ref } from 'react'
import { DisplayError } from './errors'
import { api } from './api'
import { formatAccountTime } from './account-time'
import { UsageChart } from './usage-chart'
import {
  billingAmountLabel, billingBalanceLabel, effectivePlan, nextBillingUpdate, planLabel, requestKindLabels,
  requestSourceLabel, requestStateLabels, requestUsageLabel, toolKindLabels,
} from './billing-display'
import { field, Filters, ListContinuation, ListStatus, PanelStatus, TimeRange, timeValue, usePagedList } from './panels'
import { mergeRequestHistory } from './request-history'
import { usePreferences } from './preferences'
import type { BillingOverview, ListMyRequestLogsResponse } from './rpc/cloud/v1/billing_pb'
import { SettingsGroup, StatusLabel } from './settings-components'
import './account-usage.css'

async function loadOverview(signal: AbortSignal) {
  const {overview} = await api.getMyBillingOverview({}, {signal})
  if (!overview) throw new DisplayError('用量概览不可用')
  return overview
}

function remainingLabel(value: number) {
  return `${value.toLocaleString('zh-CN', {maximumFractionDigits: 1})}%`
}

export function useSidebarBilling(open: boolean) {
  const [overview, setOverview] = useState<BillingOverview>()
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const request = new AbortController()
    setError('')
    async function refresh() {
      try {
        const value = await loadOverview(request.signal)
        if (!request.signal.aborted) {setOverview(value);setError('')}
      } catch {
        if (!request.signal.aborted) setError('读取失败，请重试')
      }
    }
    void refresh()
    window.addEventListener('focus',refresh)
    window.addEventListener('billing-changed', refresh)
    return () => {
      request.abort()
      window.removeEventListener('focus', refresh)
      window.removeEventListener('billing-changed', refresh)
    }
  }, [open, attempt])
  useEffect(() => {
    if (!overview) return
    const sub = overview.subscription
    const now = Date.now()
    let delay = nextBillingUpdate(overview) - now + 100
    if (sub?.endsAt && !sub.active) {
      const retry = Number(sub.endsAt) - now + 6000
      if (retry > 0) delay = Math.min(delay, retry)
    }
    if (!Number.isFinite(delay)) return
    const timeout = setTimeout(() => setAttempt(n => n + 1), Math.min(2147483647, Math.max(1000, delay)))
    return () => clearTimeout(timeout)
  }, [overview])
  return {overview,error,retry:()=>setAttempt(value=>value+1)}
}

export function UsagePopover({ref, open, manage, billing}: {ref: Ref<HTMLDivElement>; open: boolean; manage: () => void; billing:ReturnType<typeof useSidebarBilling>}) {
  const {overview,error,retry}=billing
  const plan = effectivePlan(overview)
  return <div ref={ref} id="usage-menu" className="usage-popover" role="group" aria-label="额度"
    data-open={open} inert={!open}>
    <div className="usage-popover-details">
      <PanelStatus busy={!overview && !error} error={error} refresh={retry} />
      {overview && <>
        <div className="usage-line usage-popover-source">
          <span>额度来源</span><span>{plan && !plan.balanceOnly ? planLabel(overview) : '账户余额'}</span>
        </div>
        <div className="usage-popover-values">
          {plan?.unlimited && <div className="usage-line"><span>套餐额度</span><span>不限</span></div>}
          {plan?.windows.map((window, index) => <div className="usage-line" key={index}>
            <span>{window.name}</span><span>剩余 {remainingLabel(window.remainingPercent)}</span>
          </div>)}
          <div className="usage-line"><span>余额</span><span>{billingBalanceLabel(overview.balance, overview.currency)}</span></div>
        </div>
      </>}
    </div>
    <hr />
    <button type="button" className="nav-row" onClick={manage}>使用情况</button>
  </div>
}

const initialFilter = {from: 0n, until: 0n, model: '', state: '', source: '', kind: ''}
const cachePercent = new Intl.NumberFormat('zh-CN', {style: 'percent', maximumFractionDigits: 1})
type UsageRows = Awaited<ReturnType<typeof api.listMyRequestLogs>>['entries']

export function UsageAnalysis() {
  const [filter, setFilter] = useState(initialFilter)
  const [calendarEnd, setCalendarEnd] = useState('')
  const [version, setVersion] = useState(0)
  const {timezone} = usePreferences()
  const key = [timezone, filter.from, filter.until, filter.model, filter.state, filter.source, filter.kind, version, calendarEnd].join('\u0000')
  const panel = usePagedList<ListMyRequestLogsResponse, bigint>({
    key, first: 0n,
    load: (before, signal) => api.listMyRequestLogs({filter, before, timezone, calendarEnd, historyOnly: !!before}, {signal}),
    next: page => page.nextBefore,
    merge: mergeRequestHistory,
  })
  const data = panel.data
  const stats = data?.stats
  return <div className="account-usage">
    <SettingsGroup title="用量历史记录">
      {stats && <UsageChart days={stats.days} from={filter.from} until={filter.until} timezone={timezone} change={setCalendarEnd} />}
    </SettingsGroup>
    <ListStatus {...panel} columns={3} />
    <SettingsGroup title="请求统计">
      <Filters variant="workspace" advanced={<>
        <label>模型<input name="model" /></label>
        <label>状态<select name="state"><option value="">全部</option>
          {Object.entries(requestStateLabels).map(([state, label]) => <option key={state} value={state}>{label}</option>)}
        </select></label>
      </>} apply={form => {
        setFilter({from: timeValue(form, 'from', timezone, filter.from), until: timeValue(form, 'until', timezone, filter.until), model: field(form, 'model'),
          state: field(form, 'state'), source: field(form, 'source'), kind: field(form, 'kind')})
        setCalendarEnd('')
        setVersion(value => value + 1)
      }}>
        <TimeRange from={filter.from} until={filter.until} />
        <label>来源<select name="source">
          <option value="">全部</option>
          {['agent', 'api', 'tool', 'other'].map(source => <option key={source} value={source}>{requestSourceLabel(source)}</option>)}
        </select></label>
        <label>类型<select name="kind">
          <option value="">全部</option>
          {Object.entries(requestKindLabels).map(([kind, label]) => <option key={kind} value={kind}>{label}</option>)}
        </select></label>
      </Filters>
      {stats &&
        <div className="log-stats">
          <div><small>请求数</small><strong>{stats.count.toLocaleString()}</strong></div>
          <div><small>成功率</small><strong>{stats.count > 0n ? cachePercent.format(Number(stats.succeeded) / Number(stats.count)) : '—'}</strong></div>
          <div><small>已使用 Token</small><strong>{stats.tokens.toLocaleString()}</strong></div>
        </div>
      }
    </SettingsGroup>
    {data && <>
      <SettingsGroup title={`进行中（${data.running.length}）`} actions={
        <button type="button" className="chip" disabled={panel.busy} onClick={() => void panel.refresh()}>刷新</button>
      }>
        <UsageTable label="进行中的请求" entries={data.running} empty="暂无进行中的请求" />
      </SettingsGroup>
      <SettingsGroup title="历史请求">
        <UsageTable label="历史请求" entries={data.entries} empty="暂无请求记录" />
        <ListContinuation {...panel} columns={3} />
      </SettingsGroup>
    </>}
  </div>
}

const requestStateTones = { running: 'neutral', succeeded: 'success', failed: 'danger', canceled: 'neutral', interrupted: 'warning' } as const

function UsageTable({entries, empty, label}: {entries: UsageRows; empty: string; label: string}) {
  const {timezone} = usePreferences()
  if (!entries.length) return <p className="subtle usage-empty">{empty}</p>
  return <div className="usage-requests" role="group" aria-label={label}>
    {entries.map(item => <details key={item.sequence}>
      <summary>
        <span>{toolKindLabels[item.kind] || item.alias || '—'}</span>
        <small>{formatAccountTime(item.startedAt, timezone)}</small>
        <StatusLabel tone={requestStateTones[item.state as keyof typeof requestStateTones]}>{requestStateLabels[item.state] || '—'}</StatusLabel>
      </summary>
      <dl>
        <dt>来源</dt><dd>{requestSourceLabel(item.source)}</dd>
        <dt>{toolKindLabels[item.kind] ? '用量' : 'Token（输入 / 输出）'}</dt><dd>{requestUsageLabel(item)}</dd>
        {item.cacheHitRate !== undefined && <><dt>缓存命中率</dt><dd>{cachePercent.format(item.cacheHitRate)}</dd></>}
        <dt>扣除余额</dt><dd>{billingAmountLabel(item.balanceAmount, item.billingCurrency)}</dd>
      </dl>
    </details>)}
  </div>
}
