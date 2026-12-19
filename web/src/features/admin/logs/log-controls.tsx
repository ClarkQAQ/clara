import { useState } from 'react'
import type { LogFilter } from '../../../rpc/cloud/v1/observability_pb'
import { api } from '../../../shared/api/api'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { Switch } from '../../../shared/ui/form-controls'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field, timeValue } from '../../../shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { Dialog } from '../../../shared/ui/dialog'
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
  if (!panel.data) return <Dialog title="保留策略" close={close}><PanelStatus {...panel} /></Dialog>
  const data=panel.data
  return <EditDialog title="保留策略" close={close} save={async form=>{
    await api.setLogRetention(kind==='requests'?{
      requestDays:Number(field(form,'days')),requestCount:Number(field(form,'count')),
      recordBodies:form.has('recordBodies'),bodyLimitBytes:byteSizeSetting(form,'bodyLimit','单侧正文上限',1n,maxRequestBodyLimit),
    }:{auditDays:Number(field(form,'days'))})
    await refresh()
  }}>
    <SettingsGroup className="admin-form-group">
      <label>保留天数<input type="number" name="days" min="1" max="3650" required defaultValue={kind==='requests'?data.requestDays:data.auditDays} /></label>
      {kind==='requests' && <label>最多保留已结束请求<input type="number" name="count" min="1" max="1000000" required defaultValue={data.requestCount} /></label>}
    </SettingsGroup>
    {kind==='requests' && <SettingsGroup className="admin-form-group" title="请求与响应正文" headingLevel="h3">
      <Switch label="记录请求与响应正文" name="recordBodies" defaultChecked={data.recordBodies} />
      <div className="setting-measurement-field">
        <span>单侧正文上限</span>
        <ByteSizeInput name="bodyLimit" label="单侧正文上限" value={data.bodyLimitBytes} minimum={1n} maximum={maxRequestBodyLimit} />
      </div>
      <small className="subtle">正文设置对新请求生效。超过上限时舍弃该侧正文。</small>
    </SettingsGroup>}
    <p className="subtle">保存后，超过保留上限的记录会被清除。</p>
  </EditDialog>
}
