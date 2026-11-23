import { useState } from 'react'
import { api } from './api'
import { AccountLink } from './admin-account-ref'
import { billingAmountLabel, requestStateLabels } from './billing-display'
import { DownloadIcon } from './openai-icons'
import { DataTable, dateLabel, PanelStatus, TextPreview, usePanel } from './panels'
import type { AccountReference, RequestLog } from './rpc/clara/v1/observability_pb'
import { Dialog, formatBytes } from './workspace'

export const requestStates = requestStateLabels
const percent=new Intl.NumberFormat('zh-CN',{style:'percent',maximumFractionDigits:1})
const rate=new Intl.NumberFormat('zh-CN',{maximumFractionDigits:1})
const protocols:Record<string,string>={responses:'Responses',completions:'Chat Completions',chat:'Chat Completions','chat.completions':'Chat Completions',chat_completions:'Chat Completions'}
const protocol=(value:string)=>protocols[value]??(value||'—')
const tokens=(count?:bigint)=>count?.toLocaleString()??'—'
const hit=(value?:number)=>value===undefined?'—':percent.format(value)
const duration=(item:RequestLog)=>item.finishedAt?(item.finishedAt-item.startedAt).toLocaleString()+' ms':'—'
const status=(item:RequestLog)=>(requestStates[item.state]??item.state)+(item.status?' · '+item.status:'')

export function RequestTable({entries,details,account,speeds,empty}: {
  entries:RequestLog[];details:(entry:RequestLog)=>void;account:(account:AccountReference)=>void;speeds:Map<bigint,number>;empty?:string
}) {
  return <DataTable nowrap empty={empty} columns={['开始时间','账号','请求模型','成功上游','输入 / 输出','缓存命中率','请求金额','状态','耗时','速度','操作']} rows={entries.map(item=>{
    const value=item.finishedAt?item.tps:speeds.get(item.sequence)
    return {id:String(item.sequence),cells:[
      dateLabel(item.startedAt),<AccountLink account={item.accountReference} open={account} />,
      <span>{item.alias||'—'}<small>{protocol(item.inboundProtocol)}</small></span>,
      item.upstream?<span>{item.upstream.model}<small>{item.upstream.channelName||item.upstream.channelId||'环境配置'} · {protocol(item.upstream.protocol)}</small></span>:'—',
      `${tokens(item.inputTokens)} / ${tokens(item.outputTokens)}`,hit(item.cacheHitRate),
      <span>{billingAmountLabel(item.amount, item.billingCurrency)}{item.priceName && <small>{item.priceName}</small>}</span>,
      status(item),duration(item),
      value===undefined?'—':rate.format(value)+(item.finishedAt?' TPS':' CPS'),
      <button className="chip" onClick={()=>details(item)}>详情</button>,
    ]}
  })} />
}

export function RequestDetail({entry,account,close}: {
  entry:RequestLog;account:(account:AccountReference)=>void;close:()=>void
}) {
  const upstream=entry.upstream
  const [direction,setDirection]=useState<'input'|'output'>('input')
  return <Dialog title="请求详情" close={close} className="request-detail">
    <div className="work-form">
      <dl className="log-fields">
        <dt>账号</dt><dd><AccountLink account={entry.accountReference} open={account} /></dd>
        <dt>模型与入站协议</dt><dd>{entry.alias||'—'} · {protocol(entry.inboundProtocol)}{entry.protocol==='responses.websocket'?' · WebSocket':entry.protocol==='agent'?' · 应用内':''}</dd>
        <dt>状态</dt><dd>{status(entry)}</dd>
        <dt>开始与结束</dt><dd>{dateLabel(entry.startedAt)} → {dateLabel(entry.finishedAt)}</dd>
        <dt>成功上游</dt><dd>{upstream?[upstream.channelName||upstream.channelId,upstream.model,upstream.keyName,protocol(upstream.protocol)].filter(Boolean).join(' · '):'—'}</dd>
        <dt>输入与输出</dt><dd>{tokens(entry.inputTokens)} / {tokens(entry.outputTokens)} token</dd>
        <dt>缓存命中率</dt><dd>{hit(entry.cacheHitRate)}</dd>
        <dt>计价区间</dt><dd>{entry.priceName || '—'}</dd>
        <dt>请求金额</dt><dd>{billingAmountLabel(entry.amount, entry.billingCurrency)}</dd>
      </dl>
      <section className="log-detail-section" aria-label="请求正文">
        <h3>请求正文</h3>
        <div className="panel-actions">
          <button className="chip" type="button" aria-pressed={direction==='input'} onClick={()=>setDirection('input')}>输入正文</button>
          <button className="chip" type="button" aria-pressed={direction==='output'} onClick={()=>setDirection('output')}>输出正文</button>
        </div>
        <LogBody key={direction} entry={entry} direction={direction} />
      </section>
      <Attempts value={entry.attemptsJson} />
      <JsonPreview title="上报用量" value={entry.usageJson} />
      <JsonPreview title={'价格快照'+(entry.priceVersion?' #'+entry.priceVersion:'')} value={entry.priceJson} />
    </div>
  </Dialog>
}

const bodyStates:Record<string,string>={disabled:'正文记录已关闭',too_large:'超过大小上限',unavailable:'旧记录没有正文',interrupted:'请求中断，输出正文未保存',incomplete:'输入正文未完整送达',pending:'请求进行中，结束后可查看输出正文'}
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
          const url=URL.createObjectURL(new Blob([Uint8Array.from(body.body)]))
          const anchor=document.createElement('a')
          anchor.href=url
          anchor.download=direction+'-'+entry.sequence+'.txt'
          anchor.click()
          window.setTimeout(()=>URL.revokeObjectURL(url),1000)
        }}><DownloadIcon />下载原文</button>
      </div>
      {content?<TextPreview value={content} bounded />:
        <small className="subtle">{content===''?'正文为空':'二进制正文可下载查看'}</small>}
    </>:body&&<small className="subtle">{bodyStates[body.state]??body.state}</small>}
  </>
}

type Attempt = {
  channel?:string;channel_name?:string;model?:string;key_name?:string;protocol?:string;status?:number;duration_ms?:number;result:string
  errors?:{at:number;duration_ms:number;status?:number;code:string;message?:string}[]
}

function Attempts({value}: {value:string}) {
  const attempts:Attempt[]=value?JSON.parse(value)??[]:[]
  return <section className="log-detail-section">
    <h3>候选尝试与错误</h3>
    {attempts.length?<ol className="log-attempts">{attempts.map((item,i)=><li key={i}>
      <strong>{[item.channel_name||item.channel,item.model,item.key_name,protocol(item.protocol||'')].filter(Boolean).join(' · ')}</strong>
      <small className="subtle">{[item.result,item.status,item.duration_ms===undefined?'':item.duration_ms.toLocaleString()+' ms'].filter(Boolean).join(' · ')}</small>
      {item.errors?.length? <ul>{item.errors.map((failure,j)=><li key={j}>
        <p>{[failure.status,failure.code,failure.message].filter(Boolean).join(' · ')}</p>
        <small className="subtle">{dateLabel(BigInt(failure.at))} · {failure.duration_ms.toLocaleString()} ms</small>
      </li>)}</ul>:null}
    </li>)}</ol>:<small className="subtle">无</small>}
  </section>
}

export function JsonPreview({title,value}: {title:string;value:string}) {
  return <div className="log-detail-section"><h3>{title}</h3>{value?<TextPreview value={JSON.stringify(JSON.parse(value),null,2)} />:<small>无</small>}</div>
}
