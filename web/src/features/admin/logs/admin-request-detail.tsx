import { Fragment, useState } from 'react'
import { api } from '../../../shared/api/api'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { AccountLink } from '../admin-account-ref'
import { billingAmountLabel, requestStateLabels, requestUsageLabel, requestToolLabel } from '../../billing/billing-display'
import { DownloadIcon } from '../../../shared/ui/openai-icons'
import { DataTable, TextPreview } from '../../../shared/ui/forms/table'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { requestDuration, requestTimings, type RequestAttempt } from './request-timing'
import type { AccountReference, RequestLog } from '../../../rpc/cloud/v1/observability_pb'
import { SettingsGroup, StatusLabel } from '../../../shared/ui/forms/settings-components'
import { Dialog } from '../../../shared/ui/dialog'
import { formatBytes } from '../../../shared/lib/format-bytes'

export const requestStates = requestStateLabels
const percent=new Intl.NumberFormat('zh-CN',{style:'percent',maximumFractionDigits:1})
const rate=new Intl.NumberFormat('zh-CN',{maximumFractionDigits:1})
const protocols:Record<string,string>={streamable_http:'Streamable HTTP',sse:'SSE',responses:'Responses',completions:'Chat Completions',chat:'Chat Completions','chat.completions':'Chat Completions',chat_completions:'Chat Completions',
  deepseek:'DeepSeek',openserp:'OpenSERP',breeze:'Breeze'}
const protocol=(value:string)=>protocols[value]??(value||'—')
const hit=(value?:number)=>value===undefined?'—':percent.format(value)
const duration=(ms?:number)=>ms===undefined?'—':ms.toLocaleString()+' ms'
const speed=(value?:number,unit='TPS')=>value===undefined?'—':rate.format(value)+' '+unit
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
  return <DataTable variant="workspace" label={label} nowrap empty={empty} columns={['开始时间','账号','模型或工具','上游','用量（输入 / 输出）','缓存命中率','请求金额','状态','总耗时','速度','操作']} rows={entries.map(item=>{
    const tool=requestToolLabel(item)
    const channel=item.upstream?.channelName||item.upstream?.channelId||'环境配置'
    return {id:String(item.sequence),cells:[
      formatAccountTime(item.startedAt, timezone),<AccountLink account={item.accountReference} open={account} />,
      tool || <span>{item.alias||'—'}<small>{protocol(item.inboundProtocol)}</small></span>,
      item.upstream?<span>{tool?channel:item.upstream.model}<small>{!tool && channel+' · '}{protocol(item.upstream.protocol)}</small></span>:'—',
      requestUsageLabel(item),hit(item.cacheHitRate),
      <span>{billingAmountLabel(item.amount, item.billingCurrency)}{item.priceName && <small>{item.priceName}</small>}</span>,
      <RequestStatus entry={item} />,duration(requestDuration(item, now).total),
      item.finishedAt ? speed(item.tps) : speed(speeds?.get(item.sequence), 'CPS'),
      <button type="button" className="workspace-row-detail" onClick={()=>details(item)}>查看详情</button>,
    ]}
  })} />
}

function RequestMetrics({entry, attempts, now}: {entry: RequestLog; attempts: RequestAttempt[]; now: number}) {
  const timing = requestTimings(entry, attempts, now)
  return [
    ['总耗时', duration(timing.total)], ['本次请求耗时', duration(timing.elapsed)],
    ['成功上游耗时', duration(timing.upstream)], ['输出速度', speed(entry.tps)],
    ['首次输出延迟', duration(timing.firstOutput)], ['输出耗时', duration(timing.output)],
    ['失败耗时', duration(timing.failed)], ['重试间隔', duration(timing.retryWait)],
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
  return <Dialog title="请求详情" close={close} className="request-detail">
    <div className="work-form admin-detail">
      <SettingsGroup title="请求信息" headingLevel="h3">
        <dl className="log-fields">
          <dt>账号</dt><dd><AccountLink account={entry.accountReference} open={account} /></dd>
          {tool ? <><dt>工具</dt><dd>{tool}</dd></> :
            <><dt>模型与入站协议</dt><dd>{entry.alias||'—'} · {protocol(entry.inboundProtocol)}{entry.protocol==='responses.websocket'?' · WebSocket':entry.protocol==='agent'?' · 应用内':''}</dd></>}
          <dt>状态</dt><dd><RequestStatus entry={entry} /></dd>
          <dt>开始与结束</dt><dd>{formatAccountTime(entry.startedAt, timezone)} → {formatAccountTime(entry.finishedAt, timezone)}</dd>
          {!tool && <RequestMetrics entry={entry} attempts={attempts} now={now} />}
          <dt>{tool?'提供商实例':'成功上游'}</dt><dd>{upstream?[upstream.channelName||upstream.channelId,upstream.model,upstream.keyName,protocol(upstream.protocol)].filter(Boolean).join(' · '):'—'}</dd>
          {tool ? <><dt>计费用量</dt><dd>{requestUsageLabel(entry)}</dd></> : <>
            <dt>输入与输出</dt><dd>{requestUsageLabel(entry)} token</dd>
            <dt>缓存命中率</dt><dd>{hit(entry.cacheHitRate)}</dd>
            <dt>计价区间</dt><dd>{entry.priceName || '—'}</dd>
          </>}
          {mcpPrice != null && <><dt>单价</dt><dd>{mcpPrice} {entry.billingCurrency} / 千次</dd></>}
          <dt>请求金额</dt><dd>{billingAmountLabel(entry.amount, entry.billingCurrency)}</dd>
        </dl>
      </SettingsGroup>
      {!tool && <SettingsGroup title="请求正文" headingLevel="h3" className="log-detail-section" actions={
        <div className="segments" role="group" aria-label="正文方向">
          <button type="button" aria-pressed={direction==='input'} onClick={()=>setDirection('input')}>输入正文</button>
          <button type="button" aria-pressed={direction==='output'} onClick={()=>setDirection('output')}>输出正文</button>
        </div>
      }>
        <LogBody key={direction} entry={entry} direction={direction} />
      </SettingsGroup>}
      <Attempts attempts={attempts} />
      {!tool && <JsonPreview title="上报用量" value={entry.usageJson} />}
      <JsonPreview title={'价格快照'+(entry.priceVersion?' #'+entry.priceVersion:'')} value={entry.priceJson} />
    </div>
  </Dialog>
}

const bodyStates:Partial<Record<string,string>>={
  pending:'等待最终输出',
  disabled:'正文记录已关闭',
  too_large:'正文超过大小上限',
  unavailable:'未记录正文，原因未知',
  interrupted:'请求中断，输出正文未保存',
  incomplete:'输入正文未完整送达',
  omitted:'此请求已省略正文',
  private:'涉及私密内容，未记录正文',
  empty:'正文为空',
  invalid_json:'正文 JSON 无法解析',
  no_final:'未获得最终 JSON',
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
        }}><DownloadIcon />下载原文</button>
      </div>
      {content?<TextPreview value={content} bounded />:
        <small className="subtle">{content===''?'正文为空':'二进制正文可下载查看'}</small>}
    </>:body&&<small className="subtle">{bodyStates[body.state]??bodyStates.unavailable}</small>}
  </>
}

function Attempts({attempts}: {attempts: RequestAttempt[]}) {
  const {timezone} = usePreferences()
  return <SettingsGroup title="候选尝试与错误" headingLevel="h3" className="log-detail-section">
    {attempts.length?<ol className="log-attempts">{attempts.map((item,i)=><li key={i}>
      <strong>{[item.channel_name||item.channel,item.model,item.key_name,protocol(item.protocol||'')].filter(Boolean).join(' · ')}</strong>
      <small className="subtle">{[item.result,item.status,item.duration_ms===undefined?'':duration(item.duration_ms)].filter(Boolean).join(' · ')}</small>
      {item.errors?.length? <ul>{item.errors.map((failure,j)=><li key={j}>
        <p>{[failure.status,failure.code,failure.message].filter(Boolean).join(' · ')}</p>
        <small className="subtle">{formatAccountTime(failure.at, timezone)} · {duration(failure.duration_ms)}</small>
      </li>)}</ul>:null}
    </li>)}</ol>:<small className="subtle">无</small>}
  </SettingsGroup>
}

export function JsonPreview({title,value}: {title:string;value:string}) {
  return <SettingsGroup title={title} headingLevel="h3" className="log-detail-section">
    {value ? <TextPreview value={JSON.stringify(JSON.parse(value), null, 2)} /> : <small>无</small>}
  </SettingsGroup>
}
