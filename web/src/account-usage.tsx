import { useEffect, useState, type Ref } from 'react'
import { DisplayError } from './errors'
import { api } from './api'
import { formatAccountTime } from './account-time'
import { Heatmap } from './admin-log-calendar'
import { billingAmountLabel, billingBalanceLabel, requestKindLabels, requestSourceLabel, requestStateLabels, requestUsageLabel, toolKindLabels } from './billing-display'
import { DataTable, field, Filters, Pager, PanelStatus, TimeRange, timeValue, usePagination, usePanel } from './panels'
import { usePreferences } from './preferences'
import type { BillingOverview } from './rpc/cloud/v1/billing_pb'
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
    const sub = overview?.subscription
    if (!sub?.endsAt) return
    const delay = Number(sub.endsAt) - Date.now() + (sub.active ? 100 : 6000)
    if (!sub.active && delay <= 0) return
    const timeout = setTimeout(() => setAttempt(n => n + 1), Math.min(2147483647, Math.max(1000, delay)))
    return () => clearTimeout(timeout)
  }, [overview])
  return {overview,error,retry:()=>setAttempt(value=>value+1)}
}

export function UsagePopover({ref, open, manage, billing}: {ref: Ref<HTMLDivElement>; open: boolean; manage: (to: 'subscription' | 'balance') => void; billing:ReturnType<typeof useSidebarBilling>}) {
  const {overview,error,retry}=billing
  const subscription = overview?.subscription?.active ? overview.subscription : undefined
  return <div ref={ref} id="usage-menu" className="usage-popover" role="group" aria-label="额度"
    data-open={open} inert={!open}>
    <div className="usage-popover-details">
      <PanelStatus busy={!overview && !error} error={error} refresh={retry} />
      {overview && <>
        <div className="usage-line usage-popover-source">
          <span>额度来源</span><span>{subscription && !subscription.balanceOnly ? subscription.name : '账户余额'}</span>
        </div>
        <div className="usage-popover-values">
          {subscription?.unlimited && <div className="usage-line"><span>套餐额度</span><span>不限</span></div>}
          {subscription?.windows.map((window, index) => <div className="usage-line" key={index}>
            <span>{window.name}</span><span>剩余 {remainingLabel(window.remainingPercent)}</span>
          </div>)}
          <div className="usage-line"><span>余额</span><span>{billingBalanceLabel(overview.balance, overview.currency)}</span></div>
        </div>
      </>}
    </div>
    <hr />
    <button type="button" className="nav-row" onClick={() => manage('subscription')}>订阅与用量</button>
    <button type="button" className="nav-row" onClick={() => manage('balance')}>余额与充值</button>
  </div>
}

const initialFilter = {from: 0n, until: 0n, model: '', state: '', source: '', kind: ''}
const cachePercent = new Intl.NumberFormat('zh-CN', {style: 'percent', maximumFractionDigits: 1})
type UsageRows = Awaited<ReturnType<typeof api.listMyRequestLogs>>['entries']

export function UsageAnalysis() {
  const [filter, setFilter] = useState(initialFilter)
  const [calendarEnd, setCalendarEnd] = useState('')
  const page = usePagination(0n)
  const {timezone} = usePreferences()
  const key = [timezone, filter.from, filter.until, filter.model, filter.state, filter.source, filter.kind, page.cursor, calendarEnd].join('\u0000')
  const panel = usePanel(async signal => ({ timezone, value: await api.listMyRequestLogs({filter, before: page.cursor, timezone, calendarEnd}, {signal}) }), key)
  const data = panel.data?.timezone === timezone ? panel.data.value : undefined
  const stats = data?.stats
  return <div className="account-usage">
    <Filters variant="workspace" advanced={<label>模型<input name="model" /></label>} apply={form => {
      setFilter({from: timeValue(form, 'from', timezone, filter.from), until: timeValue(form, 'until', timezone, filter.until), model: field(form, 'model'),
        state: field(form, 'state'), source: field(form, 'source'), kind: field(form, 'kind')})
      setCalendarEnd('')
      page.reset()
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
    <PanelStatus {...panel} />
    {stats && <>
      <div className="log-stats">
        <div><small>请求数</small><strong>{stats.count.toLocaleString()}</strong></div>
        <div><small>成功率</small><strong>{stats.count > 0n ? cachePercent.format(Number(stats.succeeded) / Number(stats.count)) : '—'}</strong></div>
        <div><small>已上报 token</small><strong>{stats.tokens.toLocaleString()}</strong></div>
      </div>
      <Heatmap days={stats.days} from={filter.from} until={filter.until} end={calendarEnd} timezone={timezone} change={setCalendarEnd} />
    </>}
    {data && <>
      <SettingsGroup title={`进行中（${data.running.length}）`} actions={
        <button type="button" className="chip" disabled={panel.busy} onClick={() => void panel.refresh()}>刷新</button>
      }>
        <UsageTable label="进行中的请求" entries={data.running} empty="暂无进行中的请求" />
      </SettingsGroup>
      <SettingsGroup title="历史请求">
        <UsageTable label="历史请求" entries={data.entries} empty="暂无请求记录" />
        <Pager variant="workspace" previous={page.previous} next={data.nextBefore ? () => page.next(data.nextBefore) : undefined} />
      </SettingsGroup>
    </>}
  </div>
}

const requestStateTones = { running: 'neutral', succeeded: 'success', failed: 'danger', canceled: 'neutral', interrupted: 'warning' } as const

function UsageTable({entries, empty, label}: {entries: UsageRows; empty: string; label: string}) {
  const {timezone} = usePreferences()
  return <DataTable variant="workspace" label={label} nowrap columns={['开始时间', '来源', '模型或工具', '用量（输入 / 输出）', '缓存命中率', '状态', '扣除余额']}
    empty={empty} rows={entries.map(item => ({
      id: String(item.sequence),
      cells: [
        formatAccountTime(item.startedAt, timezone), requestSourceLabel(item.source), toolKindLabels[item.kind] || item.alias || '—',
        requestUsageLabel(item),
        item.cacheHitRate === undefined ? '—' : cachePercent.format(item.cacheHitRate),
        requestStateLabels[item.state]
          ? <StatusLabel tone={requestStateTones[item.state as keyof typeof requestStateTones]}>{requestStateLabels[item.state]}</StatusLabel>
          : '—',
        billingAmountLabel(item.balanceAmount, item.billingCurrency),
      ],
    }))} />
}
