import { useEffect, useId, useState, type Ref } from 'react'
import { DisplayError } from './errors'
import { api } from './api'
import { formatAccountTime } from './account-time'
import { Heatmap } from './admin-log-calendar'
import { billingAmountLabel, billingBalanceLabel, requestSourceLabel, requestStateLabels, subscriptionEndLabel } from './billing-display'
import { DataTable, field, Filters, Pager, PanelStatus, TimeRange, timeValue, usePagination, usePanel } from './panels'
import { usePreferences } from './preferences'
import type { BillingOverview } from './rpc/cloud/v1/billing_pb'
import { SettingRow, SettingsGroup, SettingsTabs, StatusLabel } from './settings-components'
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
    return () => {request.abort();window.removeEventListener('focus',refresh)}
  }, [open, attempt])
  return {overview,error,retry:()=>setAttempt(value=>value+1)}
}

export function UsagePopover({ref, open, manage, billing}: {ref: Ref<HTMLDivElement>; open: boolean; manage: () => void; billing:ReturnType<typeof useSidebarBilling>}) {
  const {overview,error,retry}=billing
  const subscription = overview?.subscription?.active ? overview.subscription : undefined
  return <div ref={ref} id="usage-menu" className="usage-popover" role="group" aria-label="额度"
    data-open={open} inert={!open}>
    <div className="usage-popover-details">
      <PanelStatus busy={!overview && !error} error={error} refresh={retry} />
      {overview && <>
        <div className="usage-line usage-popover-source">
          <span>额度来源</span><span>{subscription?.name ?? '账户余额'}</span>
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
    <button type="button" className="nav-row" onClick={manage}>管理用量</button>
  </div>
}

const usageViews = [{id: 'overview', label: '概览'}, {id: 'analysis', label: '分析'}]

export function AccountUsage() {
  const id = useId()
  const [view, setView] = useState('overview')
  return <div className="account-usage">
    <SettingsTabs label="用量视图" items={usageViews} value={view} onChange={setView} id={id} />
    {usageViews.map(item => <div key={item.id} id={`${id}-${item.id}-panel`} role="tabpanel"
      aria-labelledby={`${id}-${item.id}-tab`} hidden={view !== item.id} tabIndex={item.id === 'overview' ? 0 : undefined}>
      {view === item.id && (item.id === 'overview' ? <UsageOverview /> : <UsageAnalysis />)}
    </div>)}
  </div>
}

function UsageOverview() {
  const {timezone} = usePreferences()
  const panel = usePanel(loadOverview)
  const overview = panel.data
  const subscription = overview?.subscription
  return <>
    <PanelStatus {...panel} />
    {overview && <>
      <SettingsGroup title="当前套餐">
        <SettingRow label="套餐">{subscription?.name || '暂无生效订阅'}</SettingRow>
        {subscription && <>
          {!subscription.active && <SettingRow label="状态"><StatusLabel>已结束</StatusLabel></SettingRow>}
          <SettingRow label="生效时间">{formatAccountTime(subscription.startsAt, timezone)}</SettingRow>
          <SettingRow label="到期时间">{subscriptionEndLabel(subscription.endsAt, timezone)}</SettingRow>
        </>}
      </SettingsGroup>
      {subscription?.active && (subscription.unlimited || subscription.windows.length > 0) && <SettingsGroup title="套餐额度">
        {subscription.unlimited ? <SettingRow label="额度">不限</SettingRow> :
          subscription.windows.map((window, index) => <div className="usage-quota" key={index}>
            <div className="usage-line"><span>{window.name}</span><span>剩余 {remainingLabel(window.remainingPercent)}</span></div>
            <progress aria-label={`${window.name}剩余百分比`} value={window.remainingPercent} max={100} />
            {window.resetsAt > 0n && <small className="subtle">重置时间 {formatAccountTime(window.resetsAt, timezone)}</small>}
          </div>)}
      </SettingsGroup>}
      <SettingsGroup title="余额">
        <SettingRow label="当前余额">{billingBalanceLabel(overview.balance, overview.currency)}</SettingRow>
      </SettingsGroup>
    </>}
  </>
}

const initialFilter = {from: 0n, until: 0n, model: '', state: '', source: ''}
const cachePercent = new Intl.NumberFormat('zh-CN', {style: 'percent', maximumFractionDigits: 1})
type UsageRows = Awaited<ReturnType<typeof api.listMyRequestLogs>>['entries']

function UsageAnalysis() {
  const [filter, setFilter] = useState(initialFilter)
  const [calendarEnd, setCalendarEnd] = useState('')
  const page = usePagination(0n)
  const {timezone} = usePreferences()
  const key = [timezone, filter.from, filter.until, filter.model, filter.state, filter.source, page.cursor, calendarEnd].join('\u0000')
  const panel = usePanel(async signal => ({ timezone, value: await api.listMyRequestLogs({filter, before: page.cursor, timezone, calendarEnd}, {signal}) }), key)
  const data = panel.data?.timezone === timezone ? panel.data.value : undefined
  const stats = data?.stats
  return <>
    <Filters variant="workspace" apply={form => {
      setFilter({from: timeValue(form, 'from', timezone, filter.from), until: timeValue(form, 'until', timezone, filter.until), model: field(form, 'model'),
        state: field(form, 'state'), source: field(form, 'source')})
      setCalendarEnd('')
      page.reset()
    }}>
      <TimeRange from={filter.from} until={filter.until} />
      <label>来源<select name="source">
        <option value="">全部</option>
        {['agent', 'api', 'other'].map(source => <option key={source} value={source}>{requestSourceLabel(source)}</option>)}
      </select></label>
      <label>模型<input name="model" /></label>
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
  </>
}

const requestStateTones = { running: 'neutral', succeeded: 'success', failed: 'danger', canceled: 'neutral', interrupted: 'warning' } as const

function UsageTable({entries, empty, label}: {entries: UsageRows; empty: string; label: string}) {
  const {timezone} = usePreferences()
  return <DataTable variant="workspace" label={label} nowrap columns={['开始时间', '来源', '请求模型', '输入 / 输出', '缓存命中率', '状态', '扣除余额']}
    empty={empty} rows={entries.map(item => ({
      id: String(item.sequence),
      cells: [
        formatAccountTime(item.startedAt, timezone), requestSourceLabel(item.source), item.alias || '—',
        `${item.inputTokens?.toLocaleString() ?? '—'} / ${item.outputTokens?.toLocaleString() ?? '—'}`,
        item.cacheHitRate === undefined ? '—' : cachePercent.format(item.cacheHitRate),
        requestStateLabels[item.state]
          ? <StatusLabel tone={requestStateTones[item.state as keyof typeof requestStateTones]}>{requestStateLabels[item.state]}</StatusLabel>
          : '—',
        billingAmountLabel(item.balanceAmount, item.billingCurrency),
      ],
    }))} />
}
