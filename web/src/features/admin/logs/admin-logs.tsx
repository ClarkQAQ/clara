import { useState } from 'react'
import type { AccountReference, ListRequestLogsResponse } from '../../../rpc/cloud/v1/observability_pb'
import { api } from '../../../shared/api/api'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { ConfirmAction } from '../../../shared/ui/dialog'
import { Switch } from '../../../shared/ui/form-controls'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { Filters, TimeRange } from '../../../shared/ui/forms/filters'
import { ListContinuation, ListStatus, usePagedList } from '../../../shared/ui/forms/paged-list'
import { SettingsGroup, StatusLabel } from '../../../shared/ui/forms/settings-components'
import { DownloadIcon, SettingsIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { requestKindLabels } from '../../billing/billing-display'
import { loadRequestHistory, mergeRequestHistory } from '../../billing/usage/request-history'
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
      <button type="button" className="chip" onClick={()=>setRetention(true)}><SettingsIcon aria-hidden="true" />保留策略</button>
      <button type="button" className="chip" disabled={!rangeValid} onClick={()=>setExporting(true)}><DownloadIcon aria-hidden="true" />导出 JSONL</button>
      <button type="button" className="chip danger" disabled={!rangeValid} onClick={()=>setClear(true)}><TrashIcon aria-hidden="true" />清除时间段</button>
    </>)}
    <Filters variant="workspace" advanced={<>
      <label>账号 ID<input name="account" /></label><label>模型 ID<input name="model" /></label>
    </>} apply={form=>{apply(form);setCalendarEnd('')}}>
      <TimeRange from={filter.from} until={filter.until} endLabel="结束时间（不含，导出或清除时必填）" />
      <label>类型<select name="kind"><option value="">全部</option>{Object.entries(requestKindLabels).map(([kind,label])=><option key={kind} value={kind}>{label}</option>)}</select></label>
      <label>状态<select name="state"><option value="">全部</option>{Object.entries(requestStates).filter(([id])=>id!=='running').map(([id,name])=><option key={id} value={id}>{name}</option>)}</select></label>
    </Filters>
    <ListStatus {...panel} columns={11} />
    {stats && <>
      <div className="log-stats">{[
        ['请求数',stats.count.toLocaleString()],['成功率',stats.count?(Number(stats.succeeded)*100/Number(stats.count)).toFixed(1)+'%':'—'],
        ['P95 延迟',stats.count?stats.p95Ms.toLocaleString()+' ms':'—'],['已使用 Token',stats.tokens.toLocaleString()],
      ].map(([name,value])=><div key={name}><small>{name}</small><strong>{value}</strong></div>)}</div>
      <Heatmap days={stats.days} from={filter.from} until={filter.until} end={calendarEnd} timezone={timezone} change={setCalendarEnd} />
    </>}
    {data && <>
      <SettingsGroup title={`进行中（${data.running.length}）`} actions={<span role="status">
        <StatusLabel tone={streamState === 'live' ? 'success' : streamState === 'denied' ? 'danger' : 'neutral'}>{streamLabels[streamState]}</StatusLabel>
      </span>}>
        <RequestTable label="进行中的请求列表" entries={data.running} details={setDetail} account={setAccount} speeds={speeds} now={now} empty="暂无进行中的请求" />
      </SettingsGroup>
      <SettingsGroup title="历史请求" className="admin-request-history">
        <RequestHistory data={data} details={setDetail} account={setAccount} />
        <ListContinuation {...panel} columns={11} />
      </SettingsGroup>
    </>}
    {detail && <RequestDetail entry={detail} account={setAccount} now={now} close={()=>setDetail(undefined)} />}
    {account && <AccountInfo account={account} close={()=>setAccount(undefined)} />}
    {exporting && <EditDialog title="导出请求日志" close={()=>setExporting(false)} submit="下载" save={async form=>{
      const result=await api.createRequestLogExport({filter,includeBodies:form.has('includeBodies')})
      const anchor=document.createElement('a')
      anchor.href=result.url
      anchor.download='request-logs.jsonl'
      anchor.click()
    }}>
      <p>{filter.from?formatAccountTime(filter.from, timezone):'最早记录'} 至 {formatAccountTime(filter.until, timezone)}（不含）</p>
      <Switch label="包含请求和响应正文" name="includeBodies" />
    </EditDialog>}
    {clear && <ConfirmAction close={() => setClear(false)} action={{
      title: '清除指定时间段', label: '清除日志', danger: true,
      description: <p>永久清除 {filter.from ? formatAccountTime(filter.from, timezone) : '最早记录'} 至 {formatAccountTime(filter.until, timezone)} 之间的已结束请求？</p>,
      run: async () => {
        await api.clearRequestLogs({from: filter.from, until: filter.until})
        await panel.refresh()
      },
    }} />}
    {retention && <Retention kind="requests" close={()=>setRetention(false)} refresh={panel.refresh} />}
  </>
}
