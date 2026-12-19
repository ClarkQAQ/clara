import { useState } from 'react'
import type { AccountReference, AuditEntry } from '../../../rpc/cloud/v1/observability_pb'
import { api } from '../../../shared/api/api'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { DataTable } from '../../../shared/ui/forms/table'
import { Filters, TimeRange } from '../../../shared/ui/forms/filters'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../shared/ui/forms/paged-list'
import { SettingsGroup, StatusLabel } from '../../../shared/ui/forms/settings-components'
import { DownloadIcon, SettingsIcon } from '../../../shared/ui/openai-icons'
import { Dialog } from '../../../shared/ui/dialog'
import { connectionActionLabels } from '../../connections/device-labels'
import { AccountInfo, AccountLink } from '../admin-account-ref'
import { AdminRefreshButton, type AdminHeading } from '../admin-components'
import { JsonPreview } from './admin-request-detail'
import { exportLog, Retention, useLogFilters } from './log-controls'

export function Audit({heading}: {heading: AdminHeading}) {
  const {timezone,filter,key,apply}=useLogFilters()
  const panel = usePagedList({
    key, first: 0n,
    load: (before, signal) => api.listAudit({filter, before}, {signal}),
    next: page => page.nextBefore,
    merge: (current, page, mode) => ({...page, entries: mergeListRows(current.entries, page.entries, mode, row => row.sequence)}),
  })
  const [detail,setDetail]=useState<AuditEntry>()
  const [account,setAccount]=useState<AccountReference>()
  const [retention,setRetention]=useState(false)
  const [exporting,setExporting]=useState(false)
  const report = useErrorReporter()
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button type="button" className="chip" onClick={()=>setRetention(true)}><SettingsIcon aria-hidden="true" />保留策略</button>
      <button type="button" className="chip" disabled={filter.until<=filter.from||exporting} onClick={()=>{
        setExporting(true)
        void exportLog('audit',api.exportAudit({filter})).catch(report).finally(()=>setExporting(false))
      }}><DownloadIcon aria-hidden="true" />{exporting?'正在导出…':'导出 JSONL'}</button>
    </>)}
    <Filters variant="workspace" advanced={<label>操作人 ID<input name="actor" /></label>} apply={apply}>
      <TimeRange from={filter.from} until={filter.until} endLabel="结束时间（不含，导出时必填）" />
      <label>动作<input name="action" placeholder="例如 account.update" /></label>
    </Filters>
    <ListStatus {...panel} columns={6} />
    {panel.data && <DataTable variant="workspace" label="审计记录列表" columns={['时间','动作','操作人','目标','结果','操作']}
      rows={panel.data.entries.map(item => ({id: String(item.sequence), cells: [
        formatAccountTime(item.createdAt, timezone),
        connectionActionLabels[item.action] ?? item.action,
        <span><AccountLink account={item.actorAccount} fallback={item.actor} open={setAccount} />
          {item.actor !== item.identity && <small>以 <AccountLink account={item.identityAccount} fallback={item.identity} open={setAccount} /> 身份</small>}
        </span>,
        <AccountLink account={item.targetAccount} fallback={item.target} open={setAccount} />,
        <StatusLabel tone={item.result === 'succeeded' ? 'success' : 'neutral'}>{item.result === 'succeeded' ? '成功' : item.result}</StatusLabel>,
        <button type="button" className="workspace-row-detail" onClick={() => setDetail(item)}>查看详情</button>,
      ]}))} />}
    <ListContinuation {...panel} columns={6} />
    {detail && <Dialog title="审计详情" close={()=>setDetail(undefined)}><div className="work-form admin-detail">
      <SettingsGroup title="操作信息" headingLevel="h3">
        <dl className="log-fields">
          <dt>动作</dt><dd>{connectionActionLabels[detail.action] && <>{connectionActionLabels[detail.action]} · </>}{detail.action}</dd>
          <dt>时间</dt><dd>{formatAccountTime(detail.createdAt, timezone)}</dd>
          <dt>原始发起人</dt><dd><AccountLink account={detail.actorAccount} fallback={detail.actor} open={setAccount} /></dd>
          <dt>操作身份</dt><dd><AccountLink account={detail.identityAccount} fallback={detail.identity} open={setAccount} /></dd>
          <dt>目标</dt><dd><AccountLink account={detail.targetAccount} fallback={detail.target} open={setAccount} /></dd>
        </dl>
      </SettingsGroup>
      <Diff before={detail.beforeJson} after={detail.afterJson} />
      <JsonPreview title="变更前" value={detail.beforeJson} /><JsonPreview title="变更后" value={detail.afterJson} />
      <JsonPreview title="操作详情" value={detail.detailsJson} />
    </div></Dialog>}
    {account && <AccountInfo account={account} close={()=>setAccount(undefined)} />}
    {retention && <Retention kind="audit" close={()=>setRetention(false)} refresh={panel.refresh} />}
  </>
}

function Diff({before,after}: {before:string;after:string}) {
  const left:Record<string,unknown>=before?JSON.parse(before):{}
  const right:Record<string,unknown>=after?JSON.parse(after):{}
  const changes=[...new Set([...Object.keys(left),...Object.keys(right)])].filter(key=>JSON.stringify(left[key])!==JSON.stringify(right[key]))
  return changes.length>0 && <SettingsGroup title="字段差异" headingLevel="h3"><DataTable variant="workspace" label="字段差异列表" columns={['字段','变更前','变更后']} rows={changes.map(key=>({
    id:key,cells:[key,JSON.stringify(left[key])??'—',JSON.stringify(right[key])??'—'],
  }))} /></SettingsGroup>
}
