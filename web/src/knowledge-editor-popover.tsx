import { useDeferredValue, useEffect, useId, useLayoutEffect, useRef, useState, type ComponentType, type ReactNode, type SVGProps } from 'react'
import { createPortal } from 'react-dom'
import { dropdownKey } from './dropdown'
import type { KnowledgeSelection } from './knowledge-api'
import { useKnowledgeSearch, useKnowledgeSpaces } from './knowledge-data'
import { FileIcon, SearchIcon, StackIcon } from './openai-icons'

type Anchor = Pick<DOMRect, 'left' | 'right' | 'top' | 'bottom'>
export type EditorAnchor = () => Anchor | undefined
export type EditorPopupItem = {id: string; label: string; icon: ComponentType<SVGProps<SVGSVGElement>>; detail?: string; action: () => void}
export type EditorPopupKind = 'blocks' | 'reference'

export function EditorPopover({anchor, above = false, close, className, children}: {
  anchor: EditorAnchor; above?: boolean; close?: () => void; className: string; children: ReactNode
}) {
  const panel = useRef<HTMLDivElement>(null)
  const latest = useRef({anchor, close})
  latest.current = {anchor, close}

  useLayoutEffect(() => {
    const root = panel.current!
    const viewport = window.visualViewport
    function place() {
      const target = latest.current.anchor()
      if (!target) {
        root.style.visibility = 'hidden'
        return
      }
      const margin = 8
      const x = (viewport?.offsetLeft ?? 0) + margin
      const y = (viewport?.offsetTop ?? 0) + margin
      const right = x + (viewport?.width ?? window.innerWidth) - margin * 2
      const bottom = y + (viewport?.height ?? window.innerHeight) - margin * 2
      if (target.top >= bottom || target.bottom <= y) {
        root.style.visibility = 'hidden'
        return
      }
      root.style.visibility = 'visible'
      root.style.maxWidth = Math.max(0,right - x) + 'px'
      const roomAbove = target.top - y - margin
      const roomBelow = bottom - target.bottom - margin
      const placeAbove = above ? roomAbove >= root.offsetHeight || roomAbove > roomBelow : roomBelow < 190 && roomAbove > roomBelow
      root.style.maxHeight = Math.max(0,Math.min(above ? 52 : 330,placeAbove ? roomAbove : roomBelow)) + 'px'
      const left = above ? (target.left + target.right - root.offsetWidth)/2 : target.left
      root.style.left = Math.max(x,Math.min(left,right - root.offsetWidth)) + 'px'
      root.style.top = (placeAbove ? target.top - margin - root.offsetHeight : target.bottom + margin) + 'px'
    }
    function outside(event: PointerEvent) {
      if (event.target instanceof Node && !root.contains(event.target)) latest.current.close?.()
    }
    const observer = new ResizeObserver(place)
    observer.observe(root)
    place()
    document.addEventListener('pointerdown',outside,true)
    window.addEventListener('scroll',place,true)
    window.addEventListener('resize',place)
    viewport?.addEventListener('scroll',place)
    viewport?.addEventListener('resize',place)
    return () => {
      observer.disconnect()
      document.removeEventListener('pointerdown',outside,true)
      window.removeEventListener('scroll',place,true)
      window.removeEventListener('resize',place)
      viewport?.removeEventListener('scroll',place)
      viewport?.removeEventListener('resize',place)
    }
  },[above,anchor])

  return createPortal(<div ref={panel} className={className}>{children}</div>,document.body)
}

export function EditorSuggestions({kind, anchor, commands, pick, dismiss}: {
  kind: EditorPopupKind; anchor: EditorAnchor; commands: EditorPopupItem[]
  pick: (item: KnowledgeSelection) => void; dismiss: (restoreFocus: boolean) => void
}) {
  const id = useId()
  const input = useRef<HTMLInputElement>(null)
  const list = useRef<HTMLDivElement>(null)
  const [query,setQuery] = useState('')
  const [index,setIndex] = useState(0)
  const term = query.trim().toLocaleLowerCase()
  const deferred = useDeferredValue(term)
  const reference = kind === 'reference'
  const spaces = useKnowledgeSpaces(reference)
  const pages = useKnowledgeSearch(reference ? deferred : '',[])
  const directory = deferred ? pages : spaces
  const loading = reference && (term !== deferred || directory.busy)
  const items: EditorPopupItem[] = reference ? [] : commands.filter(item => item.label.toLocaleLowerCase().includes(term))
  function add(item: KnowledgeSelection) {
    items.push({id: item.pageId || item.spaceId, label: item.title, icon: item.pageId ? FileIcon : StackIcon,
      detail:item.spaceName, action:() => pick(item)})
  }
  if (reference && term === deferred) {
    for (const hit of pages.items) {
      if (hit.page) add({spaceId:hit.page.spaceId,pageId:hit.page.id,title:hit.page.title,spaceName:hit.spaceName})
    }
    for (const space of spaces.items) {
      if (!space.deletedAt && !space.invited && space.name.toLocaleLowerCase().includes(deferred)) {
        add({spaceId:space.id,pageId:'',title:space.name})
      }
    }
  }
  const current = Math.min(index,Math.max(0,items.length - 1))
  const more = reference && directory.cursor && !directory.busy ? directory.more : undefined

  useLayoutEffect(() => {input.current?.focus({preventScroll:true})},[])
  useEffect(() => {
    const container = list.current
    const item = document.getElementById(id + '-' + current)
    if (!container || !item) return
    const visible = container.getBoundingClientRect()
    const bounds = item.getBoundingClientRect()
    if (bounds.top < visible.top) container.scrollTop += bounds.top - visible.top
    else if (bounds.bottom > visible.bottom) container.scrollTop += bounds.bottom - visible.bottom
  },[id,current])

  function select(item: EditorPopupItem) {
    dismiss(false)
    item.action()
  }

  const label = reference ? '引用 Wiki 页面或空间' : '插入内容块'
  return <EditorPopover anchor={anchor} close={() => dismiss(false)} className="wiki-editor-suggestions">
    <label className="wiki-editor-suggestion-search"><SearchIcon />
      <input ref={input} role="combobox" aria-label={label} aria-expanded="true" aria-autocomplete="list" aria-controls={id}
        aria-activedescendant={items.length ? id + '-' + current : undefined} value={query}
        placeholder={reference ? '搜索 Wiki 页面或空间' : '查找内容块'}
        onChange={event => {setQuery(event.target.value);setIndex(0)}} onKeyDown={event => {
          if (event.nativeEvent.isComposing || event.key === 'Process') return
          dropdownKey(event,current,items.length,setIndex,i => select(items[i]),() => dismiss(event.key === 'Escape'),more)
        }} />
    </label>
    <div ref={list} className="wiki-editor-suggestion-scroll">
      <div id={id} role="listbox" aria-label={label} aria-busy={loading}>
        {items.map((item,i) => <button key={item.id} id={id + '-' + i} type="button" role="option" tabIndex={-1}
          aria-selected={i === current} onPointerMove={event => {if (event.pointerType === 'mouse') setIndex(i)}}
          onMouseDown={event => event.preventDefault()} onClick={() => select(item)}>
          <item.icon aria-hidden="true" /><span>{item.label}</span>{item.detail && <small>{item.detail}</small>}
        </button>)}
      </div>
      {loading && <p role="status">正在读取…</p>}
      {!loading && !directory.error && !items.length && <p role="status">没有匹配项</p>}
      {!loading && reference && directory.error && <button type="button" onClick={() => void directory.refresh()}>重试</button>}
      {!loading && !directory.error && more && <button type="button" onClick={more}>加载更多</button>}
    </div>
  </EditorPopover>
}
