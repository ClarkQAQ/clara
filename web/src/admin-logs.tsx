import { PureComponent, createRef, useEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from './api'
import { formatAccountTime } from './account-time'
import { AdminRefreshButton, type AdminHeading } from './admin-components'
import { requestKindLabels } from './billing-display'
import { ConfirmAction } from './dialog'
import { useErrorReporter } from './error-provider'
import type { AccountReference, AuditEntry, ListRequestLogsResponse, LogFilter, RequestLog } from './rpc/cloud/v1/observability_pb'
import { DataTable, EditDialog, field, Filters, ListContinuation, ListStatus, mergeListRows, PanelStatus, TimeRange, timeValue, usePagedList, usePanel } from './panels'
import { loadRequestHistory, mergeRequestHistory } from './request-history'
import { usePreferences } from './preferences'
import { Dialog } from './workspace'
import { connectionActionLabels } from './account-activity'
import { AccountInfo, AccountLink } from './admin-account-ref'
import { Heatmap } from './admin-log-calendar'
import { JsonPreview, RequestDetail, RequestTable, requestStates } from './admin-request-detail'
import { Switch } from './form-controls'
import { DownloadIcon, SettingsIcon, TrashIcon } from './openai-icons'
import { ByteSizeInput } from './admin-settings-inputs'
import { byteSizeSetting } from './admin-settings-values'
import { SettingsGroup, StatusLabel } from './settings-components'

const maxRequestBodyLimit = 2147483647n

type Filter = Omit<LogFilter,'$typeName'>
const initialFilter:Filter={from:0n,until:0n,account:'',model:'',state:'',actor:'',action:'',kind:''}
const streamLabels = {
  connecting: '正在连接',
  live: '实时更新',
  reconnecting: '正在重新连接…',
  denied: '实时连接权限已失效',
} as const

async function exportLog(name:string,stream:AsyncIterable<{jsonl:Uint8Array}>) {
  const chunks:ArrayBuffer[]=[]
  for await (const {jsonl} of stream) chunks.push(Uint8Array.from(jsonl).buffer)
  const url=URL.createObjectURL(new Blob(chunks,{type:'application/x-ndjson'}))
  const anchor=document.createElement('a')
  anchor.href=url
  anchor.download=name+'.jsonl'
  anchor.click()
  setTimeout(()=>URL.revokeObjectURL(url),1000)
}

function useLogFilters() {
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

function Retention({kind,close,refresh}: {kind:'requests'|'audit';close:()=>void;refresh:()=>Promise<void>}) {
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

type HistoryProps = {
  data: ListRequestLogsResponse
  details: (entry: RequestLog) => void
  account: (account: AccountReference) => void
}
type ScrollAnchor = {scroller: HTMLElement; row: Element; top: number}

class RequestHistory extends PureComponent<HistoryProps> {
  private table = createRef<HTMLDivElement>()

  getSnapshotBeforeUpdate(previous: HistoryProps): ScrollAnchor | null {
    const table = this.table.current
    if (!table || previous.data.running === this.props.data.running) return null
    const scroller = table.closest<HTMLElement>('.page-content')
    if (!scroller) return null
    const top = scroller.getBoundingClientRect().top
    if (table.getBoundingClientRect().top >= top) return null
    const rows = table.querySelector('tbody')?.rows
    if (!rows) return null
    let low = 0
    let high = rows.length
    while (low < high) {
      const mid = Math.floor((low + high) / 2)
      if (rows[mid].getBoundingClientRect().bottom <= top) low = mid + 1
      else high = mid
    }
    const row = rows[low]
    return row ? {scroller, row, top: row.getBoundingClientRect().top} : null
  }

  componentDidUpdate(_props: HistoryProps, _state: unknown, anchor: ScrollAnchor | null) {
    if (anchor?.row.isConnected) anchor.scroller.scrollTop += anchor.row.getBoundingClientRect().top - anchor.top
  }

  render() {
    const {data, details, account} = this.props
    return <div ref={this.table}>
      <RequestTable label="历史请求列表" entries={data.entries} details={details} account={account} />
    </div>
  }
}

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
  const [selection,setDetail]=useState<RequestLog>()
  const [account,setAccount]=useState<AccountReference>()
  const [speeds,setSpeeds]=useState(new Map<bigint,number>())
  const [now, setNow] = useState(Date.now)
  const running = !!data?.running.length
  useEffect(() => {
    if (!running) return
    setNow(Date.now())
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [running])
  const [exporting,setExporting]=useState(false)
  const [streamState,setStreamState]=useState<keyof typeof streamLabels>('connecting')
  const snapshot=useRef(data)
  snapshot.current=data
  const ready=data!==undefined
  useEffect(()=>{
    if (!ready) return
    const controller=new AbortController()
    let cursor=snapshot.current?.cursor??0n
    let refreshTimer:number|undefined
    let retryTimer:number|undefined
    let retryDelay=500
    const scheduleRefresh=()=>{
      if (refreshTimer!==undefined) return
      refreshTimer=window.setTimeout(()=>{
        refreshTimer=undefined
        void panel.refresh(true)
      },400)
    }
    async function watch() {
      while(!controller.signal.aborted) {
        try {
          for await (const event of api.watchRequestLogs({after:cursor},{signal:controller.signal})) {
            setStreamState('live')
            retryDelay=500
            cursor=event.cursor
            if (event.reset) {
              await panel.refresh()
              if (snapshot.current && snapshot.current.cursor>cursor) cursor=snapshot.current.cursor
              break
            }
            if (event.entry) {
              const updated=event.entry
              setDetail(previous=>previous?.sequence===updated.sequence?updated:previous)
              scheduleRefresh()
            }
            if (event.speedSample) setSpeeds(new Map(event.speeds.map(speed=>[speed.sequence,speed.cps])))
          }
        } catch (reason) {
          if (controller.signal.aborted) break
          setSpeeds(new Map())
          const code=ConnectError.from(reason).code
          if(code===Code.Unauthenticated || code===Code.PermissionDenied) {
            setStreamState('denied')
            break
          }
        }
        if (controller.signal.aborted) break
        setSpeeds(new Map())
        setStreamState('reconnecting')
        await new Promise<void>(resolve=>{retryTimer=window.setTimeout(resolve,retryDelay)})
        retryDelay=Math.min(retryDelay*2,8000)
      }
    }
    void watch()
    return ()=>{
      controller.abort()
      window.clearTimeout(refreshTimer)
      window.clearTimeout(retryTimer)
    }
  },[ready,panel.refresh])

  const rangeValid=filter.until>filter.from
  const stats=data?.stats
  const detail=selection&&(selection.finishedAt?selection:data?.running.find(item=>item.sequence===selection.sequence)
    ?? data?.entries.find(item=>item.sequence===selection.sequence) ?? selection)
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
