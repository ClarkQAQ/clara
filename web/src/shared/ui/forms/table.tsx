import { useState, type ReactNode } from 'react'
import { DotsIcon } from '../openai-icons'
import { SidebarMenu, type SidebarMenuItem } from '../sidebar-menu'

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

export function Pager({previous, next}: {previous?: () => void; next?: () => void}) {
  if (!previous && !next) return null
  return <div className="panel-actions">
    <button type="button" className="chip" disabled={!previous} onClick={previous}>上一页</button>
    <button type="button" className="chip" disabled={!next} onClick={next}>下一页</button>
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
