import { locale, t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import type { AccountReference, ListRequestLogsResponse } from '../../../../web/src/rpc/cloud/v1/observability_pb'
import { api } from '../../../../web/src/shared/api/api'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { Switch } from '../../../../web/src/shared/ui/form-controls'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { Filters, TimeRange } from '../../../../web/src/shared/ui/forms/filters'
import { ListContinuation, ListStatus, usePagedList } from '../../../../web/src/shared/ui/forms/paged-list'
import { SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { DownloadIcon, SettingsIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { requestKindLabels } from '@clara/billing/web/billing-display'
import { loadRequestHistory, mergeRequestHistory } from '@clara/billing/web/usage/request-history'
import { AccountInfo } from '../admin-account-ref'
import type { AdminHeading } from '../admin-components'
import { Heatmap } from './admin-log-calendar'
import { RequestDetail, requestStates, RequestTable } from './admin-request-detail'
import { Retention, useLogFilters } from './log-controls'
import { RequestHistory } from './request-history'
import { streamLabels, useRequestStream } from './use-request-stream'

export function Requests({heading}: {heading: AdminHeading}) {
  const {timezone,filter,key,apply}=useLogFilters()
  const [calendarEnd,setCalendarEnd]=useState('')
  const panel = usePagedList<ListRequestLogsResponse, bigint>({
    key: key + ':' + calendarEnd + ':' + timezone,
    first: 0n,
    load: (before, signal, current) => loadRequestHistory(before, current, cursor =>
      api.listRequestLogs({filter, before: cursor, timezone, calendarEnd, historyOnly: !!cursor}, {signal})),
    next: page => page.nextBefore,
    merge: mergeRequestHistory,
  })
  const data = panel.data
  const [clear,setClear]=useState(false)
  const [retention,setRetention]=useState(false)
  const [account,setAccount]=useState<AccountReference>()
  const [exporting,setExporting]=useState(false)
  const { now, speeds, detail, setDetail, streamState } = useRequestStream(data, panel.refresh)
  const rangeValid=filter.until>filter.from
  const stats=data?.stats
  return <>
    {heading(<>
      <button type="button" className="chip" onClick={()=>setRetention(true)}><SettingsIcon aria-hidden="true" />{t('admin.logs.retention')}</button>
      <button type="button" className="chip" disabled={!rangeValid} onClick={()=>setExporting(true)}><DownloadIcon aria-hidden="true" />{t('admin.logs.export')}</button>
      <button type="button" className="chip danger" disabled={!rangeValid} onClick={()=>setClear(true)}><TrashIcon aria-hidden="true" />{t('admin.logs.clearRange')}</button>
    </>)}
    <Filters variant="workspace" advanced={<>
      <label>{t('admin.account.id')}<input name="account" /></label><label>{t('admin.logs.modelId')}<input name="model" /></label>
    </>} apply={form=>{apply(form);setCalendarEnd('')}}>
      <TimeRange from={filter.from} until={filter.until} endLabel={t('admin.logs.endRequired')} />
      <label>{t('admin.type')}<select name="kind"><option value="">{t('common.all')}</option>{Object.entries(requestKindLabels()).map(([kind,label])=><option key={kind} value={kind}>{label}</option>)}</select></label>
      <label>{t('common.status')}<select name="state"><option value="">{t('common.all')}</option>{Object.entries(requestStates).filter(([id])=>id!=='running').map(([id,name])=><option key={id} value={id}>{name}</option>)}</select></label>
    </Filters>
    <ListStatus {...panel} columns={11} />
    {stats && <>
      <div className="log-stats">{[
        [t('admin.logs.requests'),stats.count.toLocaleString(locale())],[t('admin.logs.successRate'),stats.count?(Number(stats.succeeded)*100/Number(stats.count)).toFixed(1)+'%':'—'],
        [t('admin.logs.latency'),stats.count?stats.p95Ms.toLocaleString(locale())+' ms':'—'],[t('admin.logs.tokens'),stats.tokens.toLocaleString(locale())],
      ].map(([name,value])=><div key={name}><small>{name}</small><strong>{value}</strong></div>)}</div>
      <Heatmap days={stats.days} from={filter.from} until={filter.until} end={calendarEnd} timezone={timezone} change={setCalendarEnd} />
    </>}
    {data && <>
      <SettingsGroup title={t('admin.logs.inProgress', {length: data.running.length})} actions={<span role="status">
        <StatusLabel tone={streamState === 'live' ? 'success' : streamState === 'denied' ? 'danger' : 'neutral'}>{streamLabels[streamState]}</StatusLabel>
      </span>}>
        <RequestTable label={t('admin.logs.active')} entries={data.running} details={setDetail} account={setAccount} speeds={speeds} now={now} empty={t('admin.logs.noActive')} />
      </SettingsGroup>
      <SettingsGroup title={t('admin.logs.history')} className="admin-request-history">
        <RequestHistory label={t('admin.logs.historyList')} data={data} details={setDetail} account={setAccount} />
        <ListContinuation {...panel} columns={11} />
      </SettingsGroup>
    </>}
    {detail && <RequestDetail entry={detail} account={setAccount} now={now} close={()=>setDetail(undefined)} />}
    {account && <AccountInfo account={account} close={()=>setAccount(undefined)} />}
    {exporting && <EditDialog title={t('admin.logs.exportTitle')} close={()=>setExporting(false)} submit={t('admin.download')} save={async form=>{
      const result=await api.createRequestLogExport({filter,includeBodies:form.has('includeBodies')})
      const anchor=document.createElement('a')
      anchor.href=result.url
      anchor.download='request-logs.jsonl'
      anchor.click()
    }}>
      <p>{t('admin.logs.range', {from: filter.from ? formatAccountTime(filter.from, timezone) : t('admin.logs.earliest'), to: formatAccountTime(filter.until, timezone)})}</p>
      <Switch label={t('admin.logs.includeBodies')} name="includeBodies" />
    </EditDialog>}
    {clear && <ConfirmAction close={() => setClear(false)} action={{
      title: t('admin.logs.confirmClear'), label: t('admin.logs.clear'), danger: true,
      description: <p>{t('admin.logs.clearNotice', {start: filter.from ? formatAccountTime(filter.from, timezone) : t('admin.logs.earliest'), end: formatAccountTime(filter.until, timezone)})}</p>,
      run: async () => {
        await api.clearRequestLogs({from: filter.from, until: filter.until})
        await panel.refresh()
      },
    }} />}
    {retention && <Retention kind="requests" close={()=>setRetention(false)} refresh={panel.refresh} />}
  </>
}
