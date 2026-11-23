import { useEffect, useState, type Ref } from 'react'
import { DisplayError } from './errors'
import { api } from './api'
import { Heatmap } from './admin-log-calendar'
import { billingAmountLabel, billingBalanceLabel, requestSourceLabel, requestStateLabels } from './billing-display'
import { DataTable, dateLabel, field, Filters, Pager, PanelStatus, TimeRange, timeValue, usePagination, usePanel } from './panels'
import type { BillingOverview } from './rpc/clara/v1/billing_pb'
import './account-usage.css'

async function loadOverview(signal: AbortSignal) {
  const {overview} = await api.getMyBillingOverview({}, {signal})
  if (!overview) throw new DisplayError('用量概览不可用')
  return overview
}

function remainingLabel(value: number) {
  return `${value.toLocaleString('zh-CN', {maximumFractionDigits: 1})}%`
}

export function UsagePopover({ref, open, manage}: {ref: Ref<HTMLDivElement>; open: boolean; manage: () => void}) {
  const [overview, setOverview] = useState<BillingOverview>()
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    if (!open) return
    const request = new AbortController()
    setError('')
    void loadOverview(request.signal).then(value => {
      if (!request.signal.aborted) setOverview(value)
    }, () => {
      if (!request.signal.aborted) setError('读取失败，请重试')
    })
    return () => request.abort()
  }, [open, attempt])

  const subscription = overview?.subscription?.active ? overview.subscription : undefined
  return <div ref={ref} id="usage-menu" className="usage-popover" role="group" aria-label="额度"
    data-open={open} inert={!open}>
    <div className="usage-popover-details">
      <PanelStatus busy={!overview && !error} error={error} refresh={() => setAttempt(value => value + 1)} />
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

export function AccountUsage() {
  const [view, setView] = useState<'overview' | 'analysis'>('overview')
  return <div className="account-usage">
    <div className="segments usage-tabs" role="group" aria-label="用量视图">
      <button type="button" aria-pressed={view === 'overview'} onClick={() => setView('overview')}>概览</button>
      <button type="button" aria-pressed={view === 'analysis'} onClick={() => setView('analysis')}>分析</button>
    </div>
    {view === 'overview' ? <UsageOverview /> : <UsageAnalysis />}
  </div>
}

function UsageOverview() {
  const panel = usePanel(loadOverview)
  const overview = panel.data
  const subscription = overview?.subscription
  return <>
    <PanelStatus {...panel} />
    {overview && <>
      <section className="usage-group">
        <h2>当前套餐</h2>
        <div className="setting-group">
          <div className="setting-row"><span>套餐</span><span>{subscription?.name || '暂无生效订阅'}</span></div>
          {subscription && <>
            {!subscription.active && <div className="setting-row"><span>状态</span><span>已结束</span></div>}
            <div className="setting-row"><span>生效时间</span><span>{dateLabel(subscription.startsAt)}</span></div>
            <div className="setting-row"><span>到期时间</span><span>{dateLabel(subscription.endsAt)}</span></div>
          </>}
        </div>
      </section>
      {subscription?.active && (subscription.unlimited || subscription.windows.length > 0) && <section className="usage-group">
        <h2>套餐额度</h2>
        {subscription.unlimited ? <div className="setting-row"><span>额度</span><span>不限</span></div> :
          subscription.windows.map((window, index) => <div className="usage-quota" key={index}>
            <div className="usage-line"><span>{window.name}</span><span>剩余 {remainingLabel(window.remainingPercent)}</span></div>
            <progress aria-label={`${window.name}剩余百分比`} value={window.remainingPercent} max={100} />
            {window.resetsAt > 0n && <small>重置时间 {dateLabel(window.resetsAt)}</small>}
          </div>)}
      </section>}
      <section className="usage-group">
        <h2>余额</h2>
        <div className="setting-group">
          <div className="setting-row"><span>当前余额</span><span>{billingBalanceLabel(overview.balance, overview.currency)}</span></div>
        </div>
      </section>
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
  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  const key = [filter.from, filter.until, filter.model, filter.state, filter.source, page.cursor, calendarEnd].join('\u0000')
  const panel = usePanel(signal => api.listMyRequestLogs({filter, before: page.cursor, timezone, calendarEnd}, {signal}), key)
  const data = panel.data
  const stats = data?.stats
  return <>
    <Filters apply={form => {
      setFilter({from: timeValue(form, 'from'), until: timeValue(form, 'until'), model: field(form, 'model'),
        state: field(form, 'state'), source: field(form, 'source')})
      setCalendarEnd('')
      page.reset()
    }}>
      <TimeRange />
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
      <Heatmap days={stats.days} from={filter.from} until={filter.until} end={calendarEnd} change={setCalendarEnd} />
    </>}
    {data && <>
      <div className="usage-line">
        <h2>进行中 <small>{data.running.length}</small></h2>
        <button className="chip" disabled={panel.busy} onClick={() => void panel.refresh()}>刷新</button>
      </div>
      <UsageTable entries={data.running} empty="暂无进行中的请求" />
      <h2>历史请求</h2>
      <UsageTable entries={data.entries} empty="暂无请求记录" />
      <Pager previous={page.previous} next={data.nextBefore ? () => page.next(data.nextBefore) : undefined} />
    </>}
  </>
}

function UsageTable({entries, empty}: {entries: UsageRows; empty: string}) {
  return <DataTable columns={['开始时间', '来源', '请求模型', '输入 / 输出', '缓存命中率', '状态', '扣除余额']}
    empty={empty} rows={entries.map(item => ({
      id: String(item.sequence),
      cells: [
        dateLabel(item.startedAt), requestSourceLabel(item.source), item.alias || '—',
        `${item.inputTokens?.toLocaleString() ?? '—'} / ${item.outputTokens?.toLocaleString() ?? '—'}`,
        item.cacheHitRate === undefined ? '—' : cachePercent.format(item.cacheHitRate),
        requestStateLabels[item.state] ?? '—',
        billingAmountLabel(item.balanceAmount, item.billingCurrency),
      ],
    }))} />
}
