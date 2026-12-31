import { locale, t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import type { ListMyRequestLogsResponse } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { api } from '../../../../web/src/shared/api/api'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { field, timeValue } from '../../../../web/src/shared/ui/forms/form-data'
import { Filters, TimeRange } from '../../../../web/src/shared/ui/forms/filters'
import { ListContinuation, ListStatus, usePagedList } from '../../../../web/src/shared/ui/forms/paged-list'
import { SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import {
  billingAmountLabel, requestKindLabels, requestSourceLabel, requestStateLabels, requestUsageLabel,
  requestToolLabel,
  toolKindLabels,
} from '../billing-display'
import { mergeRequestHistory } from './request-history'
import { UsageChart } from './usage-chart'

const initialFilter = {from: 0n, until: 0n, model: '', state: '', source: '', kind: ''}
const cachePercent = (value: number) => value.toLocaleString(locale(), {style: 'percent', maximumFractionDigits: 1})
type UsageRows = Awaited<ReturnType<typeof api.listMyRequestLogs>>['entries']

export function UsageAnalysis() {
  const [filter, setFilter] = useState(initialFilter)
  const [calendarEnd, setCalendarEnd] = useState('')
  const [version, setVersion] = useState(0)
  const {timezone} = usePreferences()
  const key = [timezone, filter.from, filter.until, filter.model, filter.state, filter.source, filter.kind, version, calendarEnd].join('\u0000')
  const panel = usePagedList<ListMyRequestLogsResponse, bigint>({
    changes: 'usage',
    key, first: 0n,
    load: (before, signal) => api.listMyRequestLogs({filter, before, timezone, calendarEnd, historyOnly: !!before}, {signal}),
    next: page => page.nextBefore,
    merge: mergeRequestHistory,
  })
  const data = panel.data
  const stats = data?.stats
  return <div className="account-usage">
    <SettingsGroup title={t('billing.usage.history')}>
      {stats && <UsageChart days={stats.days} from={filter.from} until={filter.until} timezone={timezone} change={setCalendarEnd} />}
    </SettingsGroup>
    <ListStatus {...panel} columns={3} />
    <SettingsGroup title={t('billing.usage.statistics')}>
      <Filters variant="workspace" advanced={<>
        <label>{t('billing.model')}<input name="model" /></label>
        <label>{t('common.status')}<select name="state"><option value="">{t('common.all')}</option>
          {Object.entries(requestStateLabels).map(([state, label]) => <option key={state} value={state}>{label}</option>)}
        </select></label>
      </>} apply={form => {
        setFilter({from: timeValue(form, 'from', timezone, filter.from), until: timeValue(form, 'until', timezone, filter.until), model: field(form, 'model'),
          state: field(form, 'state'), source: field(form, 'source'), kind: field(form, 'kind')})
        setCalendarEnd('')
        setVersion(value => value + 1)
      }}>
        <TimeRange from={filter.from} until={filter.until} />
        <label>{t('billing.usage.source')}<select name="source">
          <option value="">{t('common.all')}</option>
          {['agent', 'api', 'tool', 'other'].map(source => <option key={source} value={source}>{requestSourceLabel(source)}</option>)}
        </select></label>
        <label>{t('billing.type')}<select name="kind">
          <option value="">{t('common.all')}</option>
          {Object.entries(requestKindLabels()).map(([kind, label]) => <option key={kind} value={kind}>{label}</option>)}
        </select></label>
      </Filters>
      {stats &&
        <div className="log-stats">
          <div><small>{t('billing.usage.requests')}</small><strong>{stats.count.toLocaleString(locale())}</strong></div>
          <div><small>{t('billing.usage.successRate')}</small><strong>{stats.count > 0n ? cachePercent(Number(stats.succeeded) / Number(stats.count)) : '—'}</strong></div>
          <div><small>{t('billing.usage.usedTokens')}</small><strong>{stats.tokens.toLocaleString(locale())}</strong></div>
        </div>
      }
    </SettingsGroup>
    {data && <>
      <SettingsGroup title={t('billing.usage.running', {length: data.running.length})} actions={
        <button type="button" className="chip" disabled={panel.busy} onClick={() => void panel.refresh()}>{t('common.refresh')}</button>
      }>
        <UsageTable label={t('billing.usage.activeRequests')} entries={data.running} empty={t('billing.usage.noRunning')} />
      </SettingsGroup>
      <SettingsGroup title={t('billing.usage.pastRequests')}>
        <UsageTable label={t('billing.usage.pastRequests')} entries={data.entries} empty={t('billing.usage.noRequests')} />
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
        <dt>{t('billing.usage.source')}</dt><dd>{requestSourceLabel(item.source)}</dd>
        <dt>{toolKindLabels[item.kind] ? t('billing.usage.amount') : t('billing.usage.tokens')}</dt><dd>{requestUsageLabel(item)}</dd>
        {item.cacheHitRate !== undefined && <><dt>{t('billing.usage.hitRate')}</dt><dd>{cachePercent(item.cacheHitRate)}</dd></>}
        <dt>{t('billing.usage.deducted')}</dt><dd>{billingAmountLabel(item.balanceAmount, item.billingCurrency)}</dd>
      </dl>
    </details>)}
  </div>
}
