import { useCallback, useEffect, useId, useRef, useState, type AriaAttributes, type ComponentType, type FormEvent, type ReactNode } from 'react'
import { accountLocalInput, parseAccountLocalTime } from './account-time'
import { DateTimePicker } from './date-time-picker'
import { Dialog } from './workspace'
import { useErrorReporter } from './error-provider'
import { errorMessage, isFormError } from './errors'
import { DotsIcon, SearchIcon, SettingsSliderIcon } from './openai-icons'
import { usePreferences } from './preferences'
import { SidebarMenu, type SidebarMenuItem } from './sidebar-menu'
import './settings-list.css'

export type NavigationIcon = ComponentType<Pick<AriaAttributes, 'aria-hidden'>>

export function NavSearch({value, change, label}: {value:string;change:(value:string)=>void;label:string}) {
  return <label className="sidebar-search"><SearchIcon /><input aria-label={label} placeholder="搜索" value={value} onChange={event=>change(event.target.value)} /></label>
}

export function NavList<Key extends string>({label, items, term, selected, choose, showHeading}: {
  label: string
  items: readonly (readonly [Key, string, NavigationIcon])[]
  term: string
  selected?: Key
  choose: (key: Key) => void
  showHeading?: boolean
}) {
  const query = term.trim().toLowerCase()
  const visible = items.filter(([,name]) => name.toLowerCase().includes(query))
  if (!visible.length) return null
  return <nav aria-label={label}>
    {showHeading && <h2 className="nav-caption">{label}</h2>}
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

export function DataTable({columns, rows, empty = '没有符合条件的记录', nowrap = false, variant, label = '数据列表'}: {
  columns: string[]; rows: {id: string; cells: ReactNode[]}[]; empty?: string; nowrap?: boolean
  variant?: 'workspace'; label?: string
}) {
  const workspace = variant === 'workspace'
  if (!rows.length) return <div className={workspace ? 'panel-empty workspace-table-empty subtle' : 'panel-empty subtle'}>{empty}</div>
  const classes = ['panel-table', nowrap ? 'panel-table-nowrap' : 'panel-table-cards', workspace && 'workspace-table']
  return <div className={classes.filter(Boolean).join(' ')}>
    <div className="panel-table-scroll" tabIndex={0} role="region" aria-label={label}>
      <table role={workspace ? 'table' : undefined}>
        <thead role={workspace ? 'rowgroup' : undefined}><tr role={workspace ? 'row' : undefined}>
          {columns.map(column => <th key={column} scope="col" role={workspace ? 'columnheader' : undefined}>{column}</th>)}
        </tr></thead>
        <tbody role={workspace ? 'rowgroup' : undefined}>{rows.map(row => <tr key={row.id} role={workspace ? 'row' : undefined}>
          {row.cells.map((cell, index) => <td key={index} data-column={columns[index]} role={workspace ? 'cell' : undefined}>{cell}</td>)}
        </tr>)}</tbody>
      </table>
    </div>
  </div>
}

export function RowActions({label, items}: {label: string; items: SidebarMenuItem[]}) {
  const [anchor, setAnchor] = useState<HTMLButtonElement | null>(null)
  const actions = items.map(item => item.items ? item : {...item, action: () => {
    anchor?.focus({preventScroll: true})
    setAnchor(null)
    item.action()
  }})
  return <>
    <button type="button" className="icon workspace-row-actions" aria-label={label} aria-haspopup="menu" aria-expanded={!!anchor}
      onClick={event => setAnchor(anchor ? null : event.currentTarget)} onKeyDown={event => {
        if (event.key !== 'ArrowDown' || anchor) return
        event.preventDefault()
        setAnchor(event.currentTarget)
      }}><DotsIcon aria-hidden="true" /></button>
    {anchor && <SidebarMenu anchor={anchor} label={label} items={actions} close={() => setAnchor(null)}
      align="end" compact className="workspace-row-menu" clipWithin=".panel-table-scroll" />}
  </>
}

export function TextPreview({value, bounded = false}: {value: string; bounded?: boolean}) {
  return <div className="json-preview">
    <pre className={bounded ? 'log-body' : undefined} tabIndex={bounded ? 0 : undefined}>{value}</pre>
  </div>
}

export function Pager({previous,next,variant}: {previous?:()=>void;next?:()=>void;variant?:'workspace'}) {
  if (!previous && !next) return null
  const buttons = <>
    <button type="button" className="chip" disabled={!previous} onClick={previous}>上一页</button>
    <button type="button" className="chip" disabled={!next} onClick={next}>下一页</button>
  </>
  return variant === 'workspace' ? <nav className="panel-actions workspace-pager" aria-label="列表分页">{buttons}</nav> :
    <div className="panel-actions">{buttons}</div>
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

export function Filters({children, apply, advanced, variant, actions}: {
  children: ReactNode; apply: (data: FormData) => void; advanced?: ReactNode; variant?: 'workspace'; actions?: ReactNode
}) {
  const [expanded, setExpanded] = useState(false)
  const [error, setError] = useState('')
  const report = useErrorReporter()
  const advancedId = useId()
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setError('')
    try {
      apply(new FormData(event.currentTarget))
    } catch (reason) {
      if (isFormError(reason)) setError(message(reason))
      else report(reason)
    }
  }
  return <>
    <form className={variant === 'workspace' ? 'panel-filters workspace-filters' : 'panel-filters'}
      aria-label={variant === 'workspace' ? '筛选记录' : undefined} onSubmit={submit}>
      {variant === 'workspace' ? <>
        <div className="workspace-filter-main">
          <div className="workspace-filter-fields">{children}</div>
          <div className="workspace-filter-actions">
            {actions}
            {advanced && <button type="button" className="chip" aria-expanded={expanded} aria-controls={advancedId}
              onClick={() => setExpanded(!expanded)}><SettingsSliderIcon aria-hidden="true" />更多筛选</button>}
            <button type="submit" className="chip">筛选</button>
          </div>
        </div>
        {advanced && <div className="workspace-filter-fields workspace-filter-extra" id={advancedId} hidden={!expanded}
          onInvalid={event => {
            const field = event.target
            if (expanded || !(field instanceof HTMLInputElement)) return
            event.preventDefault()
            setExpanded(true)
            requestAnimationFrame(() => field.reportValidity())
          }}>{advanced}</div>}
      </> : <>{children}<button type="submit" className="chip"><SettingsSliderIcon />筛选</button></>}
    </form>
    {error && <p className="error" role="alert">{error}</p>}
  </>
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
  from?:bigint;until?:bigint;labelPrefix?:string;endLabel?:string
}) {
  const {timezone} = usePreferences()
  return <>
    <DateTimePicker key={'from-' + timezone} mode="date-time" label={labelPrefix + '开始时间'} name="from" timezone={timezone}
      defaultValue={from ? accountLocalInput(from, timezone) : ''} />
    <DateTimePicker key={'until-' + timezone} mode="date-time" label={labelPrefix + endLabel} name="until" timezone={timezone}
      defaultValue={until ? accountLocalInput(until, timezone) : ''} />
  </>
}

export function field(data:FormData,name:string) {return String(data.get(name) ?? '').trim()}
export function timeValue(data:FormData,name:string,timezone:string,original?:bigint) {
  const value=field(data,name)
  return value ? parseAccountLocalTime(value, timezone, original || undefined) : 0n
}
