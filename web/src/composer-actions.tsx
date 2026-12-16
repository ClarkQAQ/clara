import { useEffect, useId, useImperativeHandle, useLayoutEffect, useRef, useState, type AriaAttributes, type ComponentType, type Ref } from 'react'
import { MessageCircle, RotateCw, Sparkles } from 'lucide-react'
import type { ChatReference } from './composer-content'
import { useComposerResults, type Suggestion } from './composer-results'
import type { ComposerAttachment } from './home-composer-draft'
import { type KnowledgeSelection } from './knowledge-api'
import { composerMenu, previewSize, sourceLabels, type ComposerSearchPriority, type ComposerSource } from './composer-menu'
import { nodeIcon } from './library-node-icon'
import { ArrowLeftIcon, ChevronDownIcon, FileIcon, FoldersIcon, PaperclipIcon, StackIcon } from './openai-icons'
import type { Skill } from './rpc/cloud/v1/workspace_pb'

export type ComposerActionsHandle = { keyDown: (event: KeyboardEvent) => boolean }
export type ComposerCommand = {
  id: string
  name: string
  description?: string
  icon: ComponentType<Pick<AriaAttributes, 'aria-hidden'>>
  aliases?: readonly string[]
  disabled?: boolean
  run: () => void
}
type Action = (ComposerCommand | Suggestion) & {disabled?: boolean; closeOnPick?: boolean}
type ActionPlacement = { above: boolean; maxHeight: number; width?: number; left?: number; top?: number; bottom?: string }

function actionIcon(item: Action) {
  if ('icon' in item) return item.icon
  switch (item.kind) {
    case 'skill': return Sparkles
    case 'chat': return MessageCircle
    case 'file': return nodeIcon(item.fileKind)
    case 'wiki': return item.reference.pageId ? FileIcon : StackIcon
  }
}

function matches(item: ComposerCommand, term: string) {
  return !term || [item.name, item.description, ...(item.aliases ?? [])].join(' ').toLocaleLowerCase().includes(term)
}

export function ComposerActions({ ref, query, priority, upload, files, pick, close, dismiss, input, uploadsDisabled, docked = false,
  commands, pickKnowledge, pickFile, projectFolder, pickChat, openChat, excludeConversationId }: {
  ref: Ref<ComposerActionsHandle>; query: string; upload?: () => void; files?: () => void
  pick: (skill: Skill) => void; close: () => void; dismiss: () => void; input: HTMLElement | null; uploadsDisabled: boolean
  priority: ComposerSearchPriority; docked?: boolean
  commands?: readonly ComposerCommand[]
  pickKnowledge?: (value: KnowledgeSelection) => void
  pickFile?: (file: ComposerAttachment) => void
  projectFolder?: string
  pickChat?: (value: ChatReference) => void
  openChat?: (id: string) => void
  excludeConversationId?: string
}) {
  const id = useId()
  const popup = useRef<HTMLDivElement>(null)
  const scroller = useRef<HTMLDivElement>(null)
  const restoreScroll = useRef<number>(undefined)
  const [activeId, setActiveId] = useState<string>()
  const [scroll, setScroll] = useState(0)
  const [height, setHeight] = useState(360)
  const [rowHeight, setRowHeight] = useState(40)
  const [{above: placedAbove, ...placement}, setPlacement] = useState<ActionPlacement>({above: false, maxHeight: 360})
  const [expanded, setExpanded] = useState<{source: ComposerSource; term: string; scroll: number; id: string}>()
  const term = query.trim()
  const needle = term.toLocaleLowerCase()
  const single = expanded?.source ?? (priority === 'skills' ? 'skills' : undefined)
  const canPickFile = !!pickFile && !uploadsDisabled
  const results = useComposerResults(priority, expanded?.source, term, {
    files: canPickFile, knowledge: !!pickKnowledge, projectFolder,
    chats: pickChat ? 'insert' : openChat ? 'open' : undefined, excludeConversationId,
  })

  function moveTo(top: number, id?: string) {
    setActiveId(id)
    setScroll(top)
    if (scroller.current) scroller.current.scrollTop = top
  }

  function back() {
    if (!expanded) return
    setExpanded(undefined)
    if (expanded.term === term) {
      restoreScroll.current = expanded.scroll
      moveTo(expanded.scroll, expanded.id)
    } else moveTo(0)
    input?.focus({preventScroll: true})
  }

  function suggestions(source: ComposerSource): Action[] {
    const {items, cursor, failed, request} = results[source]
    if (single && source !== single) return []
    const preview = !single && (items.length > previewSize || !!cursor)
    if (preview) {
      const id = 'more-' + source
      return [...items.slice(0, previewSize), {
        id, name: '更多' + sourceLabels[source], icon: ChevronDownIcon,
        run() {
          setExpanded({source, term, scroll: scroller.current?.scrollTop ?? scroll, id})
          moveTo(0)
        },
      }]
    }
    if (failed) return [...items, {
      id: 'retry-' + source, icon: RotateCw, name: '重试', description: sourceLabels[source] + '加载失败', run: request,
    }]
    return items
  }

  const attachments: ComposerCommand[] = []
  if (!uploadsDisabled && upload && files) {
    attachments.push(
      {id: 'upload', name: '添加照片和文件', description: '从计算机上传', icon: PaperclipIcon, aliases: ['/attach'], run: upload},
      {id: 'files', name: '添加资料空间文件', description: '浏览并搜索你的文件', icon: FoldersIcon, run: files},
    )
  }
  const hint = !term && canPickFile ? '输入内容以搜索文件、聊天或页面' : ''
  const {groups, options, rows} = composerMenu<Action>(priority, {
    attachments: attachments.filter(item => matches(item, needle)),
    commands: (commands ?? []).filter(item => matches(item, needle)).map(item => ({...item, closeOnPick: true})),
    files: suggestions('files'), chats: suggestions('chats'), pages: suggestions('pages'),
    spaces: suggestions('spaces'), skills: suggestions('skills'),
  }, hint, expanded?.source)
  const activeIndex = activeId === undefined ? -1 : options.findIndex(({item}) => item.id === activeId && !item.disabled)
  const active = activeIndex === -1 ? options.findIndex(({item}) => !item.disabled) : activeIndex
  const activeRow = options[active]?.row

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
      const showAbove = above > below && (docked || below < 380)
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
      const touch = window.matchMedia('(any-pointer: coarse)').matches
      setRowHeight(Math.max(touch ? 40 : 30, Math.ceil(parseFloat(getComputedStyle(element).fontSize) * 2.1)))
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
    moveTo(0)
  }, [priority, term])

  const first = Math.max(0, Math.floor(scroll / rowHeight) - 3)
  const last = Math.min(rows, Math.ceil((scroll + height) / rowHeight) + 3)
  useLayoutEffect(() => {
    const element = scroller.current
    if (element && restoreScroll.current !== undefined) {
      element.scrollTop = restoreScroll.current
      restoreScroll.current = undefined
      setScroll(element.scrollTop)
      return
    }
    if (!element || activeRow === undefined || activeIndex < 0) return
    const top = activeRow * rowHeight
    if (top < element.scrollTop) element.scrollTop = top
    else if (top + rowHeight > element.scrollTop + element.clientHeight) element.scrollTop = top + rowHeight - element.clientHeight
    setScroll(element.scrollTop)
  }, [activeIndex, activeRow, rowHeight, height, single])

  const list = single && results[single]
  useEffect(() => {
    if (!list || !list.cursor || list.busy || list.failed) return
    if (scroll + height >= (rows - 4) * rowHeight) list.request()
  }, [list, scroll, height, rows, rowHeight])

  useEffect(() => {
    if (!input) return
    input.setAttribute('aria-controls', id)
    input.setAttribute('aria-autocomplete', 'list')
    if (activeRow !== undefined && activeRow >= first && activeRow < last) input.setAttribute('aria-activedescendant', id + '-' + active)
    else input.removeAttribute('aria-activedescendant')
    return () => {
      input.removeAttribute('aria-controls')
      input.removeAttribute('aria-autocomplete')
      input.removeAttribute('aria-activedescendant')
    }
  }, [input, id, active, activeRow, first, last])

  function runAction(item?: Action) {
    if (!item || item.disabled) return
    if ('run' in item) {
      if (item.closeOnPick) close()
      item.run()
    } else if (item.kind === 'skill') pick(item.skill)
    else if (item.kind === 'wiki') pickKnowledge?.(item.reference)
    else if (item.kind === 'chat' && pickChat) pickChat(item.reference)
    else {
      close()
      if (item.kind === 'file') pickFile?.(item.file)
      else openChat?.(item.reference.conversationId)
    }
  }

  useImperativeHandle(ref, () => ({keyDown(event) {
    if (event.isComposing) return false
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      if (expanded) back()
      else dismiss()
      return true
    }
    if (event.key === 'Enter' && !event.shiftKey) {
      event.preventDefault()
      runAction(options[active]?.item)
      return true
    }
    if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return false
    event.preventDefault()
    const direction = event.key === 'ArrowDown' ? 1 : -1
    let next = active === -1 ? (direction === 1 ? 0 : options.length - 1) : active + direction
    while (next >= 0 && next < options.length && options[next].item.disabled) next += direction
    if (next < 0 || next >= options.length) next = active
    if (next === -1) return true
    setActiveId(options[next].item.id)
    return true
  }}))

  const label = single ? sourceLabels[single] : '添加内容'
  const needsQuery = !term && (single === 'pages' || single === 'files' || single === 'chats')
  const empty = needsQuery ? '输入内容以搜索' + label : '没有匹配的' + (single ? label : '内容')
  const busy = Object.values(results).some(result => result.busy)
  return <div ref={popup} className="composer-actions" popover={docked ? 'manual' : undefined} data-above={placedAbove}
    data-expanded={!!expanded} aria-busy={busy} style={placement}>
    {expanded && <button className="composer-action-back" type="button" aria-label="返回全部结果"
      onMouseDown={event => event.preventDefault()} onClick={back}><ArrowLeftIcon aria-hidden="true" />{label}</button>}
    <div ref={scroller} className="composer-action-scroll" role="listbox" aria-label={priority === 'skills' ? '选择技能' : label} id={id}
      onScroll={event => setScroll(event.currentTarget.scrollTop)}>
      <div className="composer-action-list" style={{height: rows * rowHeight}}>
        {groups.map(group => {
          const offset = group.top + Number(!!group.label)
          const start = group.start + Math.max(0, first - offset)
          const end = Math.min(group.end, group.start + last - offset)
          if (start >= end && !group.hint) return null
          return <div key={group.kind} role={group.label ? 'group' : undefined} aria-label={group.label || undefined}>
            {group.label && <div className="composer-action-heading" aria-hidden="true"
              style={{top: group.top * rowHeight, height: rowHeight}}>{group.label}</div>}
            {group.hint ? <div className="composer-action-hint" role="status"
              style={{top: offset * rowHeight, height: rowHeight}}>{group.hint}</div> : options.slice(start, end).map(({item, row}, i) => {
              const index = start + i
              const Icon = actionIcon(item)
              return <button type="button" key={item.id} id={id + '-' + index} className="composer-action" role="option" aria-selected={index === active}
                aria-label={item.name} aria-description={item.description} aria-disabled={item.disabled} disabled={item.disabled}
                title={item.description} style={{top: row * rowHeight, height: rowHeight}}
                onPointerMove={event => {if (event.pointerType === 'mouse' && !item.disabled) setActiveId(item.id)}} onMouseDown={event => event.preventDefault()} onClick={() => runAction(item)}>
                <Icon aria-hidden="true" />
                <span className="composer-action-name">{item.name}</span>
                {item.description && <span className="composer-action-description">{item.description}</span>}
              </button>
            })}
          </div>
        })}
      </div>
      {busy && <p className="composer-action-status" role="status">{term ? '正在搜索…' : '正在加载…'}</p>}
      {!busy && !rows && <p className="composer-action-status" role="status">{empty}</p>}
    </div>
  </div>
}
