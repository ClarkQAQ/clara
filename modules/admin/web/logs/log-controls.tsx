import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import type { LogFilter } from '../../../../web/src/rpc/cloud/v1/observability_pb'
import { api } from '../../../../web/src/shared/api/api'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { Switch } from '../../../../web/src/shared/ui/form-controls'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field, timeValue } from '../../../../web/src/shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { ByteSizeInput } from '../system/admin-settings-inputs'
import { byteSizeSetting } from '../system/admin-settings-values'

const maxRequestBodyLimit = 2147483647n

type Filter = Omit<LogFilter,'$typeName'>
const initialFilter:Filter={from:0n,until:0n,account:'',model:'',state:'',actor:'',action:'',kind:''}

export async function exportLog(name:string,stream:AsyncIterable<{jsonl:Uint8Array}>) {
  const chunks:ArrayBuffer[]=[]
  for await (const {jsonl} of stream) chunks.push(Uint8Array.from(jsonl).buffer)
  const url=URL.createObjectURL(new Blob(chunks,{type:'application/x-ndjson'}))
  const anchor=document.createElement('a')
  anchor.href=url
  anchor.download=name+'.jsonl'
  anchor.click()
  setTimeout(()=>URL.revokeObjectURL(url),1000)
}

export function useLogFilters() {
  const {timezone} = usePreferences()
  const [filter,setFilter]=useState(initialFilter)
  const [version,setVersion]=useState(0)
  function apply(data:FormData) {
    setFilter({from:timeValue(data,'from',timezone,filter.from),until:timeValue(data,'until',timezone,filter.until),account:field(data,'account'),model:field(data,'model'),
      state:field(data,'state'),actor:field(data,'actor'),action:field(data,'action'),kind:field(data,'kind')})
    setVersion(value=>value+1)
  }
  return {timezone,filter,key:String(version),apply}
}

export function Retention({kind,close,refresh}: {kind:'requests'|'audit';close:()=>void;refresh:()=>Promise<void>}) {
  const panel=usePanel(signal=>api.getLogRetention({}, {signal}))
  usePageChange('admin-retention', () => void panel.refresh(true))
  if (!panel.data) return <Dialog title={t('admin.logs.retention')} close={close}><PanelStatus {...panel} /></Dialog>
  const data=panel.data
  return <EditDialog title={t('admin.logs.retention')} close={close} save={async form=>{
    await api.setLogRetention(kind==='requests'?{
      requestDays:Number(field(form,'days')),requestCount:Number(field(form,'count')),
      recordBodies:form.has('recordBodies'),bodyLimitBytes:byteSizeSetting(form,'bodyLimit',t('admin.logs.bodyLimit'),1n,maxRequestBodyLimit),
    }:{auditDays:Number(field(form,'days'))})
    await refresh()
  }}>
    <SettingsGroup className="admin-form-group">
      <label>{t('admin.logs.days')}<input type="number" name="days" min="1" max="3650" required defaultValue={kind==='requests'?data.requestDays:data.auditDays} /></label>
      {kind==='requests' && <label>{t('admin.logs.maxFinished')}<input type="number" name="count" min="1" max="1000000" required defaultValue={data.requestCount} /></label>}
    </SettingsGroup>
    {kind==='requests' && <SettingsGroup className="admin-form-group" title={t('admin.logs.bodies')} headingLevel="h3">
      <Switch label={t('admin.logs.recordBodies')} name="recordBodies" defaultChecked={data.recordBodies} />
      <div className="setting-measurement-field">
        <span>{t('admin.logs.bodyLimit')}</span>
        <ByteSizeInput name="bodyLimit" label={t('admin.logs.bodyLimit')} value={data.bodyLimitBytes} minimum={1n} maximum={maxRequestBodyLimit} />
      </div>
      <small className="subtle">{t('admin.logs.bodyPolicy')}</small>
    </SettingsGroup>}
    <p className="subtle">{t('admin.logs.retentionWarning')}</p>
  </EditDialog>
}
