import { type AriaAttributes, type ComponentType } from 'react'
import { SearchIcon } from '../openai-icons'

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
