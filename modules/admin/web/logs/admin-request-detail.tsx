import { locale, t } from '../../../../web/src/shared/i18n'
import { Fragment, useState } from 'react'
import { api } from '../../../../web/src/shared/api/api'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { AccountLink } from '../admin-account-ref'
import { billingAmountLabel, requestStateLabels, requestUsageLabel, requestToolLabel } from '@clara/billing/web/billing-display'
import { DownloadIcon } from '../../../../web/src/shared/ui/openai-icons'
import { DataTable, TextPreview } from '../../../../web/src/shared/ui/forms/table'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { requestDuration, requestTimings, type RequestAttempt } from './request-timing'
import type { AccountReference, RequestLog } from '../../../../web/src/rpc/cloud/v1/observability_pb'
import { SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { formatBytes } from '../../../../web/src/shared/lib/format-bytes'

export const requestStates = requestStateLabels
const percent = (value: number) => value.toLocaleString(locale(),{style:'percent',maximumFractionDigits:1})
const rate = (value: number) => value.toLocaleString(locale(),{maximumFractionDigits:1})
const protocols:Record<string,string>={streamable_http:'Streamable HTTP',sse:'SSE',responses:'Responses',completions:'Chat Completions',chat:'Chat Completions','chat.completions':'Chat Completions',chat_completions:'Chat Completions',
  deepseek:'DeepSeek',openserp:'OpenSERP',sdcpp:'sd.cpp',breeze:'Breeze'}
const protocol=(value:string)=>protocols[value]??(value||'—')
const hit=(value?:number)=>value===undefined?'—':percent(value)
const duration=(ms?:number)=>ms===undefined?'—':ms.toLocaleString(locale())+' ms'
const speed=(value?:number,unit='TPS')=>value===undefined?'—':rate(value)+' '+unit
const status=(item:RequestLog)=>(requestStates[item.state]??item.state)+(item.status?' · '+item.status:'')

function RequestStatus({entry}: {entry: RequestLog}) {
  const tone = entry.state === 'succeeded' ? 'success' : entry.state === 'failed' ? 'danger' :
    entry.state === 'interrupted' ? 'warning' : 'neutral'
  return <StatusLabel tone={tone}>{status(entry)}</StatusLabel>
}

export function RequestTable({label,entries,details,account,speeds,empty,now=Date.now()}: {
  label:string;entries:RequestLog[];details:(entry:RequestLog)=>void;account:(account:AccountReference)=>void;speeds?:Map<bigint,number>;empty?:string;now?:number
}) {
  const {timezone} = usePreferences()
  return <DataTable variant="workspace" label={label} nowrap empty={empty} columns={['column.start','column.account','column.targetName','column.source','column.tokens','column.cache','column.cost','column.status','column.duration','column.speed','column.actions']} rows={entries.map(item=>{
    const tool=requestToolLabel(item)
    const channel=item.upstream?.channelName||item.upstream?.channelId||t('admin.request.environment')
    return {id:String(item.sequence),cells:[
      formatAccountTime(item.startedAt, timezone),<AccountLink account={item.accountReference} open={account} />,
      tool || <span>{item.alias||'—'}<small>{protocol(item.inboundProtocol)}</small></span>,
      item.upstream?<span>{tool?channel:item.upstream.model}<small>{!tool && channel+' · '}{protocol(item.upstream.protocol)}</small></span>:'—',
      requestUsageLabel(item),hit(item.cacheHitRate),
      <span>{billingAmountLabel(item.amount, item.billingCurrency)}{item.priceName && <small>{item.priceName}</small>}</span>,
      <RequestStatus entry={item} />,duration(requestDuration(item, now).total),
      item.finishedAt ? speed(item.tps) : speed(speeds?.get(item.sequence), 'CPS'),
      <button type="button" className="workspace-row-detail" onClick={()=>details(item)}>{t('admin.feedback.detail')}</button>,
    ]}
  })} />
}

function RequestMetrics({entry, attempts, now}: {entry: RequestLog; attempts: RequestAttempt[]; now: number}) {
  const timing = requestTimings(entry, attempts, now)
  return [
    [t('admin.request.duration'), duration(timing.total)], [t('admin.request.attemptDuration'), duration(timing.elapsed)],
    [t('admin.request.upstreamDuration'), duration(timing.upstream)], [t('admin.request.speed'), speed(entry.tps)],
    [t('admin.request.firstOutput'), duration(timing.firstOutput)], [t('admin.request.outputDuration'), duration(timing.output)],
    [t('admin.request.failureDuration'), duration(timing.failed)], [t('admin.request.retry'), duration(timing.retryWait)],
  ].map(([label, value]) => <Fragment key={label}>
    <dt>{label}</dt><dd className="log-metric">{value}</dd>
  </Fragment>)
}

export function RequestDetail({entry,account,close,now}: {
  entry:RequestLog;account:(account:AccountReference)=>void;close:()=>void;now:number
}) {
  const {timezone} = usePreferences()
  const upstream=entry.upstream
  const tool=requestToolLabel(entry)
  const mcpPrice = entry.kind === 'mcp' && entry.priceJson ? JSON.parse(entry.priceJson)?.price : undefined
  const attempts: RequestAttempt[] = entry.attemptsJson ? JSON.parse(entry.attemptsJson) ?? [] : []
  const [direction,setDirection]=useState<'input'|'output'>('input')
  return <Dialog title={t('admin.request.details')} close={close} className="request-detail">
    <div className="work-form admin-detail">
      <SettingsGroup title={t('admin.request.info')} headingLevel="h3">
        <dl className="log-fields">
          <dt>{t('admin.account')}</dt><dd><AccountLink account={entry.accountReference} open={account} /></dd>
          {tool ? <><dt>{t('admin.tools')}</dt><dd>{tool}</dd></> :
            <><dt>{t('admin.request.model')}</dt><dd>{entry.alias||'—'} · {protocol(entry.inboundProtocol)}{entry.protocol==='responses.websocket'?' · WebSocket':entry.protocol==='agent'?t('admin.request.inApp'):''}</dd></>}
          <dt>{t('common.status')}</dt><dd><RequestStatus entry={entry} /></dd>
          <dt>{t('admin.request.startEnd')}</dt><dd>{formatAccountTime(entry.startedAt, timezone)} → {formatAccountTime(entry.finishedAt, timezone)}</dd>
          {!tool && <RequestMetrics entry={entry} attempts={attempts} now={now} />}
          <dt>{tool?t('admin.request.provider'):t('admin.request.upstream')}</dt><dd>{upstream?[upstream.channelName||upstream.channelId,upstream.model,upstream.keyName,protocol(upstream.protocol)].filter(Boolean).join(' · '):'—'}</dd>
          {tool ? <><dt>{t('admin.request.billable')}</dt><dd>{requestUsageLabel(entry)}</dd></> : <>
            <dt>{t('billing.usage.tokens')}</dt><dd>{requestUsageLabel(entry)}</dd>
            <dt>{t('admin.request.hitRate')}</dt><dd>{hit(entry.cacheHitRate)}</dd>
            <dt>{t('admin.request.period')}</dt><dd>{entry.priceName || '—'}</dd>
          </>}
          {mcpPrice != null && <><dt>{t('admin.request.unitPrice')}</dt><dd>{mcpPrice} {entry.billingCurrency} {t('admin.request.perThousand')}</dd></>}
          <dt>{t('admin.request.amount')}</dt><dd>{billingAmountLabel(entry.amount, entry.billingCurrency)}</dd>
        </dl>
      </SettingsGroup>
      {!tool && <SettingsGroup title={t('admin.request.body')} headingLevel="h3" className="log-detail-section" actions={
        <div className="segments" role="group" aria-label={t('admin.request.direction')}>
          <button type="button" aria-pressed={direction==='input'} onClick={()=>setDirection('input')}>{t('admin.request.input')}</button>
          <button type="button" aria-pressed={direction==='output'} onClick={()=>setDirection('output')}>{t('admin.request.output')}</button>
        </div>
      }>
        <LogBody key={direction} entry={entry} direction={direction} />
      </SettingsGroup>}
      <Attempts attempts={attempts} />
      {!tool && <JsonPreview title={t('admin.request.usage')} value={entry.usageJson} />}
      <JsonPreview title={t('admin.request.priceSnapshot')+(entry.priceVersion?' #'+entry.priceVersion:'')} value={entry.priceJson} />
    </div>
  </Dialog>
}

const bodyStates:Partial<Record<string,string>>={
  get pending() { return t('admin.request.pending') },
  get disabled() { return t('admin.request.disabled') },
  get too_large() { return t('admin.request.tooLarge') },
  get unavailable() { return t('admin.request.unknown') },
  get interrupted() { return t('admin.request.interrupted') },
  get incomplete() { return t('admin.request.incomplete') },
  get omitted() { return t('admin.request.omitted') },
  get private() { return t('admin.request.private') },
  get empty() { return t('admin.request.empty') },
  get invalid_json() { return t('admin.request.invalidJSON') },
  get no_final() { return t('admin.request.noFinalJSON') },
}
function LogBody({entry,direction}: {entry:RequestLog;direction:'input'|'output'}) {
  const panel=usePanel(signal=>api.getRequestLogBody({sequence:entry.sequence,direction},{signal}),String(direction==='output'?entry.finishedAt:entry.sequence))
  const body=panel.data
  let content:string|undefined
  if (body?.state==='saved') {
    try {content=new TextDecoder('utf-8',{fatal:true,ignoreBOM:true}).decode(body.body)}
    catch { /* The download retains the original bytes. */ }
  }
  return <>
    <PanelStatus {...panel} />
    {body?.state==='saved'?<>
      <div className="panel-actions">
        <small className="subtle">{body.format} · {formatBytes(BigInt(body.body.byteLength))}</small>
        <button className="chip" type="button" onClick={()=>{
          const format=body.format.split(';',1)[0].trim().toLowerCase()
          const extension=format==='application/json'?'json':'txt'
          const url=URL.createObjectURL(new Blob([Uint8Array.from(body.body)],{type:body.format}))
          const anchor=document.createElement('a')
          anchor.href=url
          anchor.download=direction+'-'+entry.sequence+'.'+extension
          anchor.click()
          window.setTimeout(()=>URL.revokeObjectURL(url),1000)
        }}><DownloadIcon />{t('admin.request.download')}</button>
      </div>
      {content?<TextPreview value={content} bounded />:
        <small className="subtle">{content===''?t('admin.request.empty'):t('admin.request.binary')}</small>}
    </>:body&&<small className="subtle">{bodyStates[body.state]??bodyStates.unavailable}</small>}
  </>
}

function Attempts({attempts}: {attempts: RequestAttempt[]}) {
  const {timezone} = usePreferences()
  return <SettingsGroup title={t('admin.request.attempts')} headingLevel="h3" className="log-detail-section">
    {attempts.length?<ol className="log-attempts">{attempts.map((item,i)=><li key={i}>
      <strong>{[item.channel_name||item.channel,item.model,item.key_name,protocol(item.protocol||'')].filter(Boolean).join(' · ')}</strong>
      <small className="subtle">{[item.result,item.status,item.duration_ms===undefined?'':duration(item.duration_ms)].filter(Boolean).join(' · ')}</small>
      {item.errors?.length? <ul>{item.errors.map((failure,j)=><li key={j}>
        <p>{[failure.status,failure.code,failure.message].filter(Boolean).join(' · ')}</p>
        <small className="subtle">{formatAccountTime(failure.at, timezone)} · {duration(failure.duration_ms)}</small>
      </li>)}</ul>:null}
    </li>)}</ol>:<small className="subtle">{t('admin.none')}</small>}
  </SettingsGroup>
}

export function JsonPreview({title,value}: {title:string;value:string}) {
  return <SettingsGroup title={title} headingLevel="h3" className="log-detail-section">
    {value ? <TextPreview value={JSON.stringify(JSON.parse(value), null, 2)} /> : <small>{t('admin.none')}</small>}
  </SettingsGroup>
}
