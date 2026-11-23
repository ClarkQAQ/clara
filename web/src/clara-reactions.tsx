import { useDeferredValue, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type RefObject } from 'react'
import { Car, Cat, ChevronLeft, Clock, Coffee, FaceSlightlySmiling, FaceSlightlySmilingPlus, Flag, Hand, Hash, Lightbulb, Medal, Search } from 'lucide-react'
import catalogUrl from '../../internal/emoji/catalog.json?url'
import { usePersonalAgentName } from './personal-agent-name'
import { TooltipButton } from './tooltip'
import './clara-reactions.css'

type EmojiEntry = { emoji: string; name: string; keywords: string[] }
type EmojiGroup = { id: string; entries: EmojiEntry[] }
type EmojiCatalog = { groups: EmojiGroup[]; aliases: Record<string, string> }

let catalogRequest: Promise<EmojiCatalog> | undefined

function loadCatalog() {
  catalogRequest ??= fetch(catalogUrl).then(response => {
    if (!response.ok) throw new Error('表情列表加载失败')
    return response.json() as Promise<EmojiCatalog>
  }).catch(error => {
    catalogRequest = undefined
    throw error
  })
  return catalogRequest
}

const quickReactions: EmojiEntry[] = [
  {emoji: '🩷', name: '爱心', keywords: []},
  {emoji: '👍', name: '赞', keywords: []},
  {emoji: '👎', name: '踩', keywords: []},
  {emoji: '‼️', name: '双感叹号', keywords: []},
  {emoji: '😂', name: '笑哭', keywords: []},
  {emoji: '✔️', name: '对勾', keywords: []},
]

const recommendedReactions = [
  ...quickReactions,
  {emoji: '👀', name: '眼睛', keywords: []},
  {emoji: '🔥', name: '火焰', keywords: []},
]

const recentGroup = 'recent'
const defaultGroup = 'Smileys & Emotion'
const recentLimit = 24
const categories: Record<string, {label: string; icon: typeof Clock}> = {
  [recentGroup]: {label: '最近使用', icon: Clock},
  'Smileys & Emotion': {label: '笑脸与情感', icon: FaceSlightlySmiling},
  'People & Body': {label: '人物与身体', icon: Hand},
  'Animals & Nature': {label: '动物与自然', icon: Cat},
  'Food & Drink': {label: '食物与饮料', icon: Coffee},
  'Travel & Places': {label: '旅行与地点', icon: Car},
  Activities: {label: '活动', icon: Medal},
  Objects: {label: '物品', icon: Lightbulb},
  Symbols: {label: '符号', icon: Hash},
  Flags: {label: '旗帜', icon: Flag},
}

function recentStorageKey(scope: string) {
  return `clara.recent-reactions.${scope}`
}

function readRecentReactions(scope?: string): string[] {
  if (!scope) return []
  try {
    const stored: unknown = JSON.parse(localStorage.getItem(recentStorageKey(scope)) ?? '[]')
    if (Array.isArray(stored)) return [...new Set(stored.filter(item => typeof item === 'string'))].slice(0, recentLimit)
  } catch {
    return []
  }
  return []
}

export function rememberClaraReaction(scope: string, emoji: string) {
  if (!emoji) return
  const recent = readRecentReactions(scope)
  try {
    localStorage.setItem(recentStorageKey(scope), JSON.stringify([emoji, ...recent.filter(item => item !== emoji)].slice(0, recentLimit)))
  } catch {
    // The selected reaction is server-backed even when local storage is unavailable.
  }
}

export function ClaraReactionButton({messageId, userEmoji, claraEmoji, onSelect, open, onOpenChange, disabled, recentKey}: {
  messageId: string; userEmoji?: string; claraEmoji?: string; onSelect: (emoji: string) => void
  open: boolean; onOpenChange: (open: boolean) => void; disabled?: boolean; recentKey?: string
}) {
  const id = useId()
  const anchor = useRef<HTMLButtonElement>(null)

  return <>
    <TooltipButton ref={anchor} className="icon clara-reaction-trigger" label="添加表情" side="above" disabled={disabled}
      aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? id : undefined} onClick={() => onOpenChange(!open)}>
      <FaceSlightlySmilingPlus aria-hidden="true" />
    </TooltipButton>
    {open && <ReactionPicker id={id} messageId={messageId} anchor={anchor} userEmoji={userEmoji} claraEmoji={claraEmoji} recentKey={recentKey}
      close={() => onOpenChange(false)} select={onSelect} />}
  </>
}

function ReactionPicker({id, messageId, anchor, userEmoji, claraEmoji, recentKey, close, select}: {
  id: string; messageId: string; anchor: RefObject<HTMLButtonElement | null>; userEmoji?: string; claraEmoji?: string
  recentKey?: string; close: () => void; select: (emoji: string) => void
}) {
  const popup = useRef<HTMLDivElement>(null)
  const closeRef = useRef(close)
  const [expanded, setExpanded] = useState(false)
  closeRef.current = close

  useLayoutEffect(() => {
    const panel = popup.current
    const trigger = anchor.current
    if (!panel || !trigger) return
    const bubble = trigger.closest('.message')?.querySelector('.bubble') ?? trigger
    const viewport = window.visualViewport
    panel.showPopover()

    function position() {
      if (!panel || !trigger) return
      const left = (viewport?.offsetLeft ?? 0) + 8
      const top = (viewport?.offsetTop ?? 0) + 8
      const width = (viewport?.width ?? innerWidth) - 16
      const height = (viewport?.height ?? innerHeight) - 16
      const rect = bubble.getBoundingClientRect()
      const anchorRect = trigger.getBoundingClientRect()
      const above = Math.max(0, rect.top - top - 6)
      const below = Math.max(0, top + height - rect.bottom - 6)
      const preferAbove = above >= 340 || above >= below || (panel.dataset.expanded === 'false' && above >= 52)
      panel.style.setProperty('--clara-picker-width', `${width}px`)
      panel.style.setProperty('--clara-picker-height', `${Math.min(height, Math.max(preferAbove ? above : below, 156))}px`)
      const size = panel.getBoundingClientRect()
      const x = anchorRect.left + (anchorRect.width - size.width) / 2
      const y = preferAbove ? rect.top - size.height - 6 : rect.bottom + 6
      panel.style.left = `${Math.max(left, Math.min(x, left + width - size.width))}px`
      panel.style.top = `${Math.max(top, Math.min(y, top + height - size.height))}px`
    }

    function outside(event: PointerEvent) {
      const target = event.target as Node
      if (!panel?.contains(target) && !trigger?.contains(target)) closeRef.current()
    }

    function escape(event: globalThis.KeyboardEvent) {
      if (event.key !== 'Escape' || event.isComposing) return
      event.preventDefault()
      event.stopPropagation()
      closeRef.current()
      trigger?.focus({preventScroll: true})
    }

    const visibility = new IntersectionObserver(([entry]) => {
      if (!entry.isIntersecting) closeRef.current()
    })
    let resizeFrame = 0
    const resize = new ResizeObserver(() => {
      cancelAnimationFrame(resizeFrame)
      resizeFrame = requestAnimationFrame(position)
    })
    visibility.observe(trigger)
    resize.observe(panel)
    resize.observe(bubble)
    position()
    document.addEventListener('pointerdown', outside, true)
    document.addEventListener('keydown', escape, true)
    window.addEventListener('scroll', position, true)
    window.addEventListener('resize', position)
    viewport?.addEventListener('resize', position)
    viewport?.addEventListener('scroll', position)
    return () => {
      panel.hidePopover()
      visibility.disconnect()
      resize.disconnect()
      cancelAnimationFrame(resizeFrame)
      document.removeEventListener('pointerdown', outside, true)
      document.removeEventListener('keydown', escape, true)
      window.removeEventListener('scroll', position, true)
      window.removeEventListener('resize', position)
      viewport?.removeEventListener('resize', position)
      viewport?.removeEventListener('scroll', position)
    }
  }, [anchor])

  useLayoutEffect(() => {
    const panel = popup.current
    const target = expanded ? panel?.querySelector<HTMLElement>(window.matchMedia('(pointer: fine)').matches ? 'input' : '.clara-reaction-search-back')
      : panel?.querySelector<HTMLElement>('[aria-pressed="true"]') ?? panel?.querySelector('button')
    target?.focus({preventScroll: true})
  }, [expanded])

  function choose(emoji: string) {
    close()
    anchor.current?.focus({preventScroll: true})
    select(emoji === userEmoji ? '' : emoji)
  }

  return <div id={id} ref={popup} popover="manual" className="clara-reaction-picker" role="dialog" aria-label="添加表情"
    data-reaction-message={messageId} data-expanded={expanded} onBlur={event => {
      if (event.relatedTarget instanceof Node && !event.currentTarget.contains(event.relatedTarget) && !anchor.current?.contains(event.relatedTarget)) close()
    }}>
    {expanded ? <EmojiLibrary userEmoji={userEmoji} claraEmoji={claraEmoji} recentKey={recentKey} select={choose} back={() => setExpanded(false)} /> :
      <div className="clara-reaction-quick" role="group" aria-label="快捷表情" onKeyDown={event => moveAmongReactions(event, 0)}>
        {quickReactions.map(entry => <EmojiButton key={entry.emoji} entry={entry} userEmoji={userEmoji} claraEmoji={claraEmoji} select={choose} />)}
        <button type="button" aria-label="更多表情" title="更多表情" onClick={() => setExpanded(true)}><FaceSlightlySmilingPlus aria-hidden="true" /></button>
      </div>}
  </div>
}

function EmojiLibrary({userEmoji, claraEmoji, recentKey, select, back}: {
  userEmoji?: string; claraEmoji?: string; recentKey?: string; select: (emoji: string) => void; back: () => void
}) {
  const [catalog, setCatalog] = useState<EmojiCatalog>()
  const [failed, setFailed] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [group, setGroup] = useState(defaultGroup)
  const [recent] = useState(() => readRecentReactions(recentKey))
  const [query, setQuery] = useState('')
  const search = useDeferredValue(query.trim().toLowerCase())
  const grid = useRef<HTMLDivElement>(null)

  useEffect(() => {
    let active = true
    setFailed(false)
    void loadCatalog().then(value => {
      if (active) setCatalog(value)
    }).catch(() => {
      if (active) setFailed(true)
    })
    return () => { active = false }
  }, [attempt])

  const entries = useMemo(() => {
    const all = catalog?.groups.flatMap(item => item.entries) ?? recommendedReactions
    if (!search) {
      if (group === recentGroup) {
        const byEmoji = new Map(all.map(entry => [entry.emoji, entry]))
        return recent.flatMap(emoji => {
          const entry = byEmoji.get(emoji)
          return entry ? [entry] : []
        })
      }
      return catalog?.groups.find(item => item.id === group)?.entries ?? []
    }
    const terms = search.split(/\s+/)
    const canonical = catalog?.aliases[search] ?? search
    const best = all.find(entry => entry.emoji === canonical || entry.name.toLowerCase() === search)
    const matches = all.filter(entry => {
      const description = `${entry.emoji} ${entry.name} ${entry.keywords.join(' ')}`.toLowerCase()
      return entry !== best && terms.every(term => description.includes(term))
    })
    return best ? [best, ...matches] : matches
  }, [catalog, group, recent, search])

  function searchKey(event: KeyboardEvent<HTMLInputElement>) {
    if (!entries.length || event.nativeEvent.isComposing) return
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      grid.current?.querySelector<HTMLButtonElement>('button')?.focus()
    }
    if (event.key === 'Enter' && query.trim().toLowerCase() === search) {
      event.preventDefault()
      select(entries[0].emoji)
    }
  }

  return <>
    <div className="clara-reaction-search">
      <button className="clara-reaction-search-back" type="button" aria-label="返回快捷表情" title="返回快捷表情" onClick={back}><ChevronLeft aria-hidden="true" /></button>
      <label>
        <Search aria-hidden="true" />
        <input type="search" aria-label="搜索表情" placeholder="搜索表情" value={query} onChange={event => setQuery(event.target.value)} onKeyDown={searchKey} />
      </label>
    </div>
    <div className="clara-reaction-categories" role="group" aria-label="表情分类">
      {[recentGroup, ...(catalog?.groups.map(item => item.id) ?? [defaultGroup])].map(id => {
        const {label, icon: Icon} = categories[id] ?? {label: id, icon: Hash}
        return <button type="button" key={id} aria-label={label} title={label} aria-pressed={!query && id === group}
          onClick={() => {setGroup(id); setQuery('')}}><Icon aria-hidden="true" /></button>
      })}
    </div>
    <div className="clara-reaction-results" key={`${group}:${search}`}>
      {!search && group === defaultGroup && <>
        <h3>推荐</h3>
        <EmojiGrid label="推荐" items={recommendedReactions} recommended userEmoji={userEmoji} claraEmoji={claraEmoji} select={select} />
      </>}
      {!search && <h3>{categories[group]?.label ?? group}</h3>}
      {entries.length > 0 && <EmojiGrid label={search ? '搜索结果' : categories[group]?.label ?? group}
        items={entries} grid={grid} userEmoji={userEmoji} claraEmoji={claraEmoji} select={select} />}
      {failed ? <div className="clara-reaction-load-error"><p role="status">表情列表加载失败</p><button type="button" onClick={() => setAttempt(value => value + 1)}>重试</button></div> :
        !catalog ? <p role="status">正在加载表情…</p> : entries.length === 0 &&
        <p role="status">{!search && group === recentGroup ? '暂无最近使用的表情' : '没有匹配的表情'}</p>}
    </div>
  </>
}

function EmojiGrid({label, items, grid, recommended, userEmoji, claraEmoji, select}: {
  label: string; items: EmojiEntry[]; grid?: RefObject<HTMLDivElement | null>; recommended?: boolean
  userEmoji?: string; claraEmoji?: string; select: (emoji: string) => void
}) {
  const [focused, setFocused] = useState(0)
  return <div ref={grid} className="clara-reaction-grid" data-recommended={recommended || undefined} role="group" aria-label={label}
    onKeyDown={event => moveAmongReactions(event, getComputedStyle(event.currentTarget).gridTemplateColumns.split(' ').length)}>
    {items.map((entry, index) => <EmojiButton key={entry.emoji} entry={entry} userEmoji={userEmoji} claraEmoji={claraEmoji}
      select={select} tabIndex={index === focused ? 0 : -1} onFocus={() => setFocused(index)} />)}
  </div>
}

function EmojiButton({entry, userEmoji, claraEmoji, select, tabIndex, onFocus}: {
  entry: EmojiEntry; userEmoji?: string; claraEmoji?: string; select: (emoji: string) => void; tabIndex?: number; onFocus?: () => void
}) {
  const personalAgentName = usePersonalAgentName()
  const owned = entry.emoji === userEmoji
  const description = (owned ? `移除我的表情 ${entry.name}` : entry.name) + (entry.emoji === claraEmoji ? `，${personalAgentName} 已添加` : '')
  return <button type="button" className="clara-reaction-emoji" aria-label={description} title={description} aria-pressed={owned}
    tabIndex={tabIndex} onFocus={onFocus} onClick={() => select(entry.emoji)}><span aria-hidden="true">{entry.emoji}</span></button>
}

function moveAmongReactions(event: KeyboardEvent<HTMLDivElement>, columns: number) {
  const buttons = Array.from(event.currentTarget.querySelectorAll('button'))
  const index = buttons.indexOf(event.target as HTMLButtonElement)
  if (index === -1) return
  let next: number
  switch (event.key) {
    case 'ArrowLeft': next = index - 1; break
    case 'ArrowRight': next = index + 1; break
    case 'ArrowUp': if (!columns) return; next = index - columns; break
    case 'ArrowDown': if (!columns) return; next = index + columns; break
    case 'Home': next = 0; break
    case 'End': next = buttons.length - 1; break
    default: return
  }
  event.preventDefault()
  buttons[Math.max(0, Math.min(buttons.length - 1, next))]?.focus()
}

export function ClaraReactionBadges({userEmoji, claraEmoji, onRemove, disabled}: {
  userEmoji?: string; claraEmoji?: string; onRemove?: () => void; disabled?: boolean
}) {
  const personalAgentName = usePersonalAgentName()
  if (!userEmoji && !claraEmoji) return null
  return <div className="clara-reaction-badges">
    {userEmoji && (onRemove ? <button type="button" data-actor="user" aria-label={`移除你的表情 ${userEmoji}`} title={`移除你的表情 ${userEmoji}`}
      disabled={disabled} onClick={onRemove}><span aria-hidden="true">{userEmoji}</span></button> :
      <span role="img" aria-label={`你的表情 ${userEmoji}`} title={`你的表情 ${userEmoji}`} data-actor="user">{userEmoji}</span>)}
    {claraEmoji && <span role="img" aria-label={`${personalAgentName} 的表情 ${claraEmoji}`} title={`${personalAgentName} 的表情 ${claraEmoji}`} data-actor="clara">{claraEmoji}</span>}
  </div>
}
