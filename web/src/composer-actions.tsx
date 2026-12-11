import { useDeferredValue, useEffect, useId, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type AriaAttributes, type ComponentType, type KeyboardEvent, type Ref } from 'react'
import { Sparkles } from 'lucide-react'
import { api } from './api'
import { type KnowledgeSelection } from './knowledge-api'
import { useKnowledgeSearch, useKnowledgeSpaces } from './knowledge-data'
import { BookOpenIcon, FileIcon, PaperclipIcon, StackIcon } from './openai-icons'
import type { Skill } from './rpc/cloud/v1/workspace_pb'

export type ComposerActionsHandle = { keyDown: (event: KeyboardEvent<HTMLTextAreaElement>) => boolean }
export type ComposerSearchPriority = 'default' | 'commands' | 'skills' | 'knowledge'
export type ComposerCommand = {
  id: string
  name: string
  description?: string
  icon: ComponentType<Pick<AriaAttributes, 'aria-hidden'>>
  aliases?: readonly string[]
  disabled?: boolean
  run: () => void
}
type Action = ComposerCommand & { kind: 'attachment' | 'command' | 'skill' | 'knowledge' }
type ActionPlacement = { above: boolean; maxHeight: number; width?: number; left?: number; top?: number; bottom?: string }

export function ComposerActions({ ref, query, priority, upload, files, pick, close, dismiss, input, uploadsDisabled, filesEnabled = true, filesLabel = '从资料空间添加', docked = false,
  commands, pickKnowledge, showKnowledgePicker }: {
  ref: Ref<ComposerActionsHandle>; query: string; upload: () => void; files: () => void
  pick: (skill: Skill) => void; close: () => void; dismiss: () => void; input: HTMLTextAreaElement | null; uploadsDisabled: boolean; filesEnabled?: boolean; filesLabel?: string
  priority: ComposerSearchPriority; docked?: boolean
  commands?: readonly ComposerCommand[]
  pickKnowledge?: (value: KnowledgeSelection) => void
  showKnowledgePicker?: () => void
}) {
  const id = useId()
  const popup = useRef<HTMLDivElement>(null)
  const scroller = useRef<HTMLDivElement>(null)
  const [skills, setSkills] = useState<Skill[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState(false)
  const [retry, setRetry] = useState(0)
  const [activeId, setActiveId] = useState<string>()
  const [scroll, setScroll] = useState(0)
  const [height, setHeight] = useState(360)
  const [rowHeight, setRowHeight] = useState(40)
  const [{above: placedAbove, ...placement}, setPlacement] = useState<ActionPlacement>({above: false, maxHeight: 360})
  const search = useDeferredValue(query)
  const knowledge = priority === 'knowledge'
  const directory = useKnowledgeSpaces(knowledge && !!pickKnowledge)
  const pages = useKnowledgeSearch(knowledge && pickKnowledge ? search : '', [])
  const skillsEnabled = !knowledge

  useEffect(() => {
    const controller = new AbortController()
    setSkills([])
    setLoading(skillsEnabled)
    setError(false)
    if (!skillsEnabled) return
    let queued: Skill[] = []
    let timer: ReturnType<typeof setTimeout> | undefined
    const flush = () => {
      clearTimeout(timer)
      timer = undefined
      if (!queued.length || controller.signal.aborted) return
      const batch = queued
      queued = []
      setSkills(previous => [...previous, ...batch])
    }
    void (async () => {
      try {
        for await (const batch of api.listSkills({}, {signal: controller.signal})) {
          if (controller.signal.aborted) return
          queued.push(...batch.skills)
          timer ??= setTimeout(flush, 50)
        }
      } catch {
        if (!controller.signal.aborted) setError(true)
      } finally {
        flush()
        if (!controller.signal.aborted) setLoading(false)
      }
    })()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [retry, skillsEnabled])

  const items = useMemo(() => {
    const term = search.trim().toLocaleLowerCase()
    if (knowledge && pickKnowledge) {
      const spaces: Action[] = directory.items.filter(item => !item.deletedAt && !item.invited && item.name.toLocaleLowerCase().includes(term))
        .map(item => ({kind:'knowledge',id:'space:' + item.id,name:item.name,icon:StackIcon,
          run:() => pickKnowledge({spaceId:item.id,pageId:'',title:item.name})}))
      const results: Action[] = pages.items.flatMap(hit => {
        const page = hit.page
        return page ? [{kind:'knowledge',id:'page:' + page.id,name:page.title,description:hit.spaceName,icon:FileIcon,
          run:() => pickKnowledge({spaceId:page.spaceId,pageId:page.id,title:page.title,spaceName:hit.spaceName})}] : []
      })
      return term ? [...results,...spaces] : [...spaces,...results]
    }
    const attachments: Action[] = []
    if (!uploadsDisabled) {
      attachments.push({kind: 'attachment', id: 'upload', name: '添加照片和文件', icon: PaperclipIcon, aliases: ['从计算机上传', '/attach'], run: upload})
      if (filesEnabled) attachments.push({kind: 'attachment', id: 'files', name: filesLabel, icon: BookOpenIcon, aliases: ['浏览并搜索你的文件'], run: files})
    }
    if (showKnowledgePicker) attachments.push({kind:'attachment',id:'wiki-reference',name:'从资料空间引用',icon:StackIcon,
      aliases:['选择 Wiki 空间或页面'],run:showKnowledgePicker})
    const commandActions: Action[] = (commands ?? []).map(command => ({...command, kind: 'command'}))
    const skillActions: Action[] = skills.map(skill => ({
      kind:'skill', id:skill.path, name:skill.name, description:[skill.packName, skill.description].filter(Boolean).join(' · '),
      icon:Sparkles, aliases:['/skills'], run:() => pick(skill),
    }))
    const groups = priority === 'commands' ? [commandActions, attachments, skillActions]
      : priority === 'skills' ? [skillActions, attachments, commandActions] : [attachments, commandActions, skillActions]
    const all = groups.flat()
    return term ? all.filter(item => [item.name, item.description, ...(item.aliases ?? [])].filter(Boolean).join(' ').toLocaleLowerCase().includes(term)) : all
  }, [commands, directory.items, files, filesEnabled, filesLabel, knowledge, pages.items, pick, pickKnowledge, priority, search, showKnowledgePicker, skills, upload, uploadsDisabled])
  const waitingForSkills = priority === 'skills' && loading && !items.some(item => item.kind === 'skill')
  const activeIndex = activeId === undefined ? -1 : items.findIndex(item => item.id === activeId && !item.disabled)
  const active = activeIndex === -1 && !waitingForSkills ? items.findIndex(item => !item.disabled) : activeIndex

  useLayoutEffect(() => {
    const panel = popup.current
    const element = scroller.current
    const composer = element?.closest('form')
    if (!panel || !element || !composer) return
    const dock = docked ? composer.closest('.knowledge-chat-window') : null
    const preceding = composer.previousElementSibling
    const workspace = !dock && preceding?.classList.contains('composer-workspace') ? preceding : null
    const viewport = window.visualViewport
    let frame = 0
    if (dock) panel.showPopover()
    const measure = () => {
      const bounds = composer.getBoundingClientRect()
      const upper = workspace?.getBoundingClientRect().top ?? bounds.top
      const top = viewport?.offsetTop ?? 0
      const bottom = top + (viewport?.height ?? window.innerHeight)
      const above = Math.max(0, Math.min(upper, bottom) - top - 12)
      const below = Math.max(0, bottom - Math.max(bounds.bottom, top) - 12)
      const showAbove = above > below && (docked || below < 240)
      const maxHeight = Math.min(380, showAbove ? above : below)
      if (dock) {
        const rect = dock.getBoundingClientRect()
        const left = viewport?.offsetLeft ?? 0
        const right = left + (viewport?.width ?? window.innerWidth)
        const width = Math.max(0, Math.min(rect.width, right - left - 16))
        setPlacement({above: showAbove, maxHeight, width,
          left: Math.min(Math.max(left + 8, rect.left), right - width - 8),
          top: showAbove ? Math.min(bounds.top, bottom) - 5 : Math.max(bounds.bottom, top) + 5})
      } else {
        const offset = showAbove ? Math.max(0, bounds.top - upper) : 0
        setPlacement({above: showAbove, maxHeight, bottom: offset ? `calc(100% + ${offset + 5}px)` : undefined})
      }
      setRowHeight(Math.max(40, parseFloat(getComputedStyle(element).fontSize) * 2.8))
      setHeight(element.clientHeight)
    }
    const update = dock ? () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(measure)
    } : measure
    const observer = new ResizeObserver(update)
    observer.observe(composer)
    observer.observe(element)
    if (workspace) observer.observe(workspace)
    if (dock) {
      observer.observe(dock)
      if (dock.parentElement) observer.observe(dock.parentElement)
    }
    window.addEventListener('resize', update)
    viewport?.addEventListener('resize', update)
    viewport?.addEventListener('scroll', update)
    measure()
    return () => {
      observer.disconnect()
      cancelAnimationFrame(frame)
      if (dock && panel.matches(':popover-open')) panel.hidePopover()
      window.removeEventListener('resize', update)
      viewport?.removeEventListener('resize', update)
      viewport?.removeEventListener('scroll', update)
    }
  }, [docked])

  useLayoutEffect(() => {
    setActiveId(undefined)
    setScroll(0)
    if (scroller.current) scroller.current.scrollTop = 0
  }, [priority, search])

  useLayoutEffect(() => {
    if (activeId !== undefined && activeIndex === -1) {
      setActiveId(undefined)
      setScroll(0)
      if (scroller.current) scroller.current.scrollTop = 0
    }
  }, [activeId, activeIndex])

  const first = Math.max(0, Math.floor(scroll / rowHeight) - 3)
  const last = Math.min(items.length, Math.ceil((scroll + height) / rowHeight) + 3)
  useEffect(() => {
    if (!input) return
    input.setAttribute('aria-controls', id)
    input.setAttribute('aria-autocomplete', 'list')
    if (active >= first && active < last) input.setAttribute('aria-activedescendant', id + '-' + active)
    else input.removeAttribute('aria-activedescendant')
    return () => {
      input.removeAttribute('aria-controls')
      input.removeAttribute('aria-autocomplete')
      input.removeAttribute('aria-activedescendant')
    }
  }, [input, id, active, first, last])

  function runAction(item?: Action) {
    if (!item || item.disabled || search !== query) return
    if (item.kind === 'command') close()
    item.run()
  }

  useImperativeHandle(ref, () => ({keyDown(event) {
    if (event.nativeEvent.isComposing) return false
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      dismiss()
      return true
    }
    if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault()
      runAction(items[active])
      return true
    }
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return false
    event.preventDefault()
    const direction = event.key === 'ArrowDown' ? 1 : -1
    let next = active === -1 ? (direction === 1 ? 0 : items.length - 1) : active + direction
    while (next >= 0 && next < items.length && items[next].disabled) next += direction
    if (next < 0 || next >= items.length) next = active
    if (next === -1) return true
    setActiveId(items[next].id)
    const element = scroller.current
    if (element) {
      const top = next * rowHeight
      if (top < element.scrollTop) element.scrollTop = top
      else if (top + rowHeight > element.scrollTop + element.clientHeight) element.scrollTop = top + rowHeight - element.clientHeight
    }
    return true
  }}))

  const knowledgeLoading = knowledge && (directory.busy || (!!search.trim() && pages.busy))
  const knowledgeError = knowledge && (directory.error || pages.error)
  return <div ref={popup} className="composer-actions" popover={docked ? 'manual' : undefined} data-above={placedAbove} id={id} role="listbox"
    aria-label={knowledge ? '选择 Wiki 引用' : '添加内容'} aria-busy={loading || knowledgeLoading || search !== query}
    style={placement}>
    <div ref={scroller} className="composer-action-scroll" onScroll={event => setScroll(event.currentTarget.scrollTop)}>
      <div className="composer-action-list" style={{height: items.length * rowHeight}}>
        {items.slice(first, last).map((item, offset) => {
          const index = first + offset
          const Icon = item.icon
          return <button type="button" key={item.id} id={id + '-' + index} className="composer-action" role="option" aria-selected={index === active}
            aria-label={item.name} aria-disabled={item.disabled} disabled={item.disabled} title={item.description} style={{top: index * rowHeight, height: rowHeight}}
            onPointerMove={() => {if (!item.disabled && !waitingForSkills) setActiveId(item.id)}} onMouseDown={event => event.preventDefault()} onClick={() => runAction(item)}>
            <Icon aria-hidden="true" />
            <span className="composer-action-name">{item.name}</span>
            {item.description && <span className="composer-action-description">{item.description}</span>}
          </button>
        })}
      </div>
      {loading && <p className="composer-action-status" role="status">正在加载技能…</p>}
      {error && <p className="composer-action-status" role="status">技能加载失败 <button type="button" onClick={() => setRetry(value => value + 1)}>重试</button></p>}
      {knowledgeLoading && <p className="composer-action-status" role="status">正在查找资料…</p>}
      {knowledgeError && <p className="composer-action-status" role="status">资料读取失败 <button type="button" onClick={() => {
        if (directory.error) void directory.refresh()
        if (pages.error) void pages.refresh()
      }}>重试</button></p>}
      {!loading && !knowledgeLoading && !error && !knowledgeError && !items.length &&
        <p className="composer-action-status" role="status">{knowledge ? '没有匹配的页面或空间' : '没有匹配的操作或技能'}</p>}
      {knowledge && (directory.cursor || pages.cursor) && <button type="button" className="chip composer-action-status" disabled={knowledgeLoading}
        onClick={() => {directory.more();pages.more()}}>加载更多</button>}
    </div>
  </div>
}
