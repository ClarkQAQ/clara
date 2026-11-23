import { useCallback, useEffect, useRef, useState, type AriaAttributes, type ComponentType, type FormEvent, type ReactNode } from 'react'
import { Dialog } from './workspace'
import { useErrorReporter } from './error-provider'
import { errorMessage, isFormError } from './errors'
import { SearchIcon, SettingsSliderIcon } from './openai-icons'

type NavigationIcon = ComponentType<Pick<AriaAttributes, 'aria-hidden'>>

export function NavSearch({value, change, label}: {value:string;change:(value:string)=>void;label:string}) {
  return <label className="sidebar-search"><SearchIcon /><input aria-label={label} placeholder="搜索" value={value} onChange={event=>change(event.target.value)} /></label>
}

export function NavList<Key extends string>({label, items, term, selected, choose}: {
  label: string
  items: readonly (readonly [Key, string, NavigationIcon])[]
  term: string
  selected?: Key
  choose: (key: Key) => void
}) {
  const query = term.trim().toLowerCase()
  const visible = items.filter(([,name]) => name.toLowerCase().includes(query))
  if (!visible.length) return null
  return <nav aria-label={label}>
    {visible.map(([key,label,Icon])=>
      <button type="button" key={key} className={'nav-row '+(selected===key?'selected':'')}
        aria-current={selected===key?'page':undefined} onClick={()=>choose(key)}><Icon aria-hidden="true" /><span className="nav-row-label">{label}</span></button>)}
  </nav>
}

export const message = errorMessage

export function usePanel<T>(load:(signal:AbortSignal)=>Promise<T>, key='') {
  const report = useErrorReporter()
  const [data,setData]=useState<T>()
  const [error,setError]=useState('')
  const [busy,setBusy]=useState(true)
  const active=useRef<AbortController>(null)
  const read=useRef(load)
  read.current=load
  const refresh=useCallback(async (quiet=false)=>{
    active.current?.abort()
    const request=new AbortController()
    active.current=request
    if (!quiet) setBusy(true)
    setError('')
    try {
      const result=await read.current(request.signal)
      if (!request.signal.aborted) setData(result)
    } catch (reason) {
      if (!request.signal.aborted) {
        setError('读取失败，请重试')
        if (!quiet) report(reason)
      }
    } finally {
      if (!request.signal.aborted) setBusy(false)
    }
  },[report])
  useEffect(()=>{
    void refresh()
    return ()=>active.current?.abort()
  },[refresh,key])
  return {data,error,busy,refresh}
}

export function PanelStatus({busy,error,refresh}: {busy:boolean;error:string;refresh:()=>void}) {
  return <>
    {busy && <p className="subtle" role="status">正在读取…</p>}
    {error && <div role="status" className="panel-error"><span>{error}</span><button className="chip" onClick={refresh}>重试</button></div>}
  </>
}

export function DataTable({columns,rows,empty='没有符合条件的记录',nowrap=false}: {
  columns:string[];rows:{id:string;cells:ReactNode[]}[];empty?:string;nowrap?:boolean
}) {
  if (!rows.length) return <div className="panel-empty subtle">{empty}</div>
  return <div className={nowrap?'panel-table panel-table-nowrap':'panel-table panel-table-cards'}>
    <div className="panel-table-scroll" tabIndex={0} role="region" aria-label="数据列表">
      <table><thead><tr>{columns.map(column=><th key={column} scope="col">{column}</th>)}</tr></thead>
        <tbody>{rows.map(row=><tr key={row.id}>{row.cells.map((cell,index)=><td key={index} data-column={columns[index]}>{cell}</td>)}</tr>)}</tbody>
      </table>
    </div>
  </div>
}

export function TextPreview({value, bounded = false}: {value: string; bounded?: boolean}) {
  return <div className="json-preview">
    <pre className={bounded ? 'log-body' : undefined} tabIndex={bounded ? 0 : undefined}>{value}</pre>
  </div>
}

export function Pager({previous,next}: {previous?:()=>void;next?:()=>void}) {
  if (!previous && !next) return null
  return <div className="panel-actions">
    <button className="chip" disabled={!previous} onClick={previous}>上一页</button>
    <button className="chip" disabled={!next} onClick={next}>下一页</button>
  </div>
}

export function usePagination<T>(first:T) {
  const [trail,setTrail]=useState([first])
  return {
    cursor:trail.at(-1)!,
    reset:()=>setTrail([first]),
    previous:trail.length>1?()=>setTrail(values=>values.slice(0,-1)):undefined,
    next:(value:T)=>setTrail(values=>[...values,value]),
  }
}

export function Filters({children, apply}: {children:ReactNode;apply:(data:FormData)=>void}) {
  return <form className="panel-filters" onSubmit={event=>{event.preventDefault();apply(new FormData(event.currentTarget))}}>
    {children}<button type="submit" className="chip"><SettingsSliderIcon />筛选</button>
  </form>
}

export function EditDialog({title,close,save,children,submit='保存',className}: {
  title:string;close:()=>void;save:(data:FormData)=>Promise<unknown>;children:ReactNode;submit?:string;className?:string
}) {
  const [busy,setBusy]=useState(false)
  const [error,setError]=useState('')
  const report = useErrorReporter()
  async function action(event:FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await save(new FormData(event.currentTarget))
      close()
    } catch (reason) {
      if (isFormError(reason)) setError(message(reason))
      else report(reason)
    } finally {setBusy(false)}
  }
  return <Dialog title={title} className={className} close={()=>{if(!busy)close()}}>
    <form className="work-form panel-edit" onSubmit={event=>void action(event)}>
      <div className="panel-scroll"><fieldset disabled={busy}>{children}</fieldset></div>
      {error && <p className="error" role="alert">{error}</p>}
      <div className="panel-actions"><button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy}>{busy?'正在保存…':submit}</button></div>
    </form>
  </Dialog>
}

export function TimeRange({from,until,labelPrefix='',endLabel='结束时间（不含）'}: {
  from?:string;until?:string;labelPrefix?:string;endLabel?:string
}) {
  return <><label>{labelPrefix}开始时间<input type="datetime-local" name="from" defaultValue={from} /></label>
    <label>{labelPrefix}{endLabel}<input type="datetime-local" name="until" defaultValue={until} /></label></>
}

export function field(data:FormData,name:string) {return String(data.get(name) ?? '').trim()}
export function timeValue(data:FormData,name:string) {
  const value=field(data,name)
  return value ? BigInt(new Date(value).getTime()) : 0n
}

export function dateLabel(value:bigint) {return value ? new Date(Number(value)).toLocaleString('zh-CN') : '—'}
