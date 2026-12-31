import { rich, t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import type { AccountReference, AuditEntry } from '../../../../web/src/rpc/cloud/v1/observability_pb'
import { api } from '../../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { DataTable } from '../../../../web/src/shared/ui/forms/table'
import { Filters, TimeRange } from '../../../../web/src/shared/ui/forms/filters'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../../web/src/shared/ui/forms/paged-list'
import { SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { DownloadIcon, SettingsIcon } from '../../../../web/src/shared/ui/openai-icons'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { connectionActionLabels } from '@clara/connections/web/device-labels'
import { AccountInfo, AccountLink } from '../admin-account-ref'
import { AdminRefreshButton, type AdminHeading } from '../admin-components'
import { JsonPreview } from './admin-request-detail'
import { exportLog, Retention, useLogFilters } from './log-controls'

export function Audit({heading}: {heading: AdminHeading}) {
  const {timezone,filter,key,apply}=useLogFilters()
  const panel = usePagedList({
    changes: 'admin-audit',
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
      <button type="button" className="chip" onClick={()=>setRetention(true)}><SettingsIcon aria-hidden="true" />{t('admin.logs.retention')}</button>
      <button type="button" className="chip" disabled={filter.until<=filter.from||exporting} onClick={()=>{
        setExporting(true)
        void exportLog('audit',api.exportAudit({filter})).catch(report).finally(()=>setExporting(false))
      }}><DownloadIcon aria-hidden="true" />{exporting?t('admin.audit.exporting'):t('admin.logs.export')}</button>
    </>)}
    <Filters variant="workspace" advanced={<label>{t('admin.audit.actorId')}<input name="actor" /></label>} apply={apply}>
      <TimeRange from={filter.from} until={filter.until} endLabel={t('admin.audit.endRequired')} />
      <label>{t('admin.audit.action')}<input name="action" placeholder={t('admin.audit.example')} /></label>
    </Filters>
    <ListStatus {...panel} columns={6} />
    {panel.data && <DataTable variant="workspace" label={t('admin.audit.list')} columns={['column.time','column.action','column.actor','column.target','column.result','column.actions']}
      rows={panel.data.entries.map(item => ({id: String(item.sequence), cells: [
        formatAccountTime(item.createdAt, timezone),
        connectionActionLabels[item.action] ?? item.action,
        <span><AccountLink account={item.actorAccount} fallback={item.actor} open={setAccount} />
          {item.actor !== item.identity && <small>{rich('admin.audit.as', {name: <AccountLink account={item.identityAccount} fallback={item.identity} open={setAccount} />})}</small>}
        </span>,
        <AccountLink account={item.targetAccount} fallback={item.target} open={setAccount} />,
        <StatusLabel tone={item.result === 'succeeded' ? 'success' : 'neutral'}>{item.result === 'succeeded' ? t('admin.success') : item.result}</StatusLabel>,
        <button type="button" className="workspace-row-detail" onClick={() => setDetail(item)}>{t('admin.feedback.detail')}</button>,
      ]}))} />}
    <ListContinuation {...panel} columns={6} />
    {detail && <Dialog title={t('admin.audit.detail')} close={()=>setDetail(undefined)}><div className="work-form admin-detail">
      <SettingsGroup title={t('admin.audit.info')} headingLevel="h3">
        <dl className="log-fields">
          <dt>{t('admin.audit.action')}</dt><dd>{connectionActionLabels[detail.action] && <>{connectionActionLabels[detail.action]} · </>}{detail.action}</dd>
          <dt>{t('admin.time')}</dt><dd>{formatAccountTime(detail.createdAt, timezone)}</dd>
          <dt>{t('admin.audit.originator')}</dt><dd><AccountLink account={detail.actorAccount} fallback={detail.actor} open={setAccount} /></dd>
          <dt>{t('admin.audit.identity')}</dt><dd><AccountLink account={detail.identityAccount} fallback={detail.identity} open={setAccount} /></dd>
          <dt>{t('admin.audit.target')}</dt><dd><AccountLink account={detail.targetAccount} fallback={detail.target} open={setAccount} /></dd>
        </dl>
      </SettingsGroup>
      <Diff before={detail.beforeJson} after={detail.afterJson} />
      <JsonPreview title={t('admin.audit.before')} value={detail.beforeJson} /><JsonPreview title={t('admin.audit.after')} value={detail.afterJson} />
      <JsonPreview title={t('admin.audit.details')} value={detail.detailsJson} />
    </div></Dialog>}
    {account && <AccountInfo account={account} close={()=>setAccount(undefined)} />}
    {retention && <Retention kind="audit" close={()=>setRetention(false)} refresh={panel.refresh} />}
  </>
}

function Diff({before,after}: {before:string;after:string}) {
  const left:Record<string,unknown>=before?JSON.parse(before):{}
  const right:Record<string,unknown>=after?JSON.parse(after):{}
  const changes=[...new Set([...Object.keys(left),...Object.keys(right)])].filter(key=>JSON.stringify(left[key])!==JSON.stringify(right[key]))
  return changes.length>0 && <SettingsGroup title={t('admin.audit.changes')} headingLevel="h3"><DataTable variant="workspace" label={t('admin.audit.diff')} columns={['column.field','column.before','column.after']} rows={changes.map(key=>({
    id:key,cells:[key,JSON.stringify(left[key])??'—',JSON.stringify(right[key])??'—'],
  }))} /></SettingsGroup>
}
