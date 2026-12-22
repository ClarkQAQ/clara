import { useState } from 'react'
import type { ListMyRequestLogsResponse } from '../../../rpc/cloud/v1/billing_pb'
import { api } from '../../../shared/api/api'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { field, timeValue } from '../../../shared/ui/forms/form-data'
import { Filters, TimeRange } from '../../../shared/ui/forms/filters'
import { ListContinuation, ListStatus, usePagedList } from '../../../shared/ui/forms/paged-list'
import { SettingsGroup, StatusLabel } from '../../../shared/ui/forms/settings-components'
import {
  billingAmountLabel, requestKindLabels, requestSourceLabel, requestStateLabels, requestUsageLabel,
  requestToolLabel,
  toolKindLabels,
} from '../billing-display'
import { mergeRequestHistory } from './request-history'
import { UsageChart } from './usage-chart'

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
        <span>{requestToolLabel(item) || item.alias || '—'}</span>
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
