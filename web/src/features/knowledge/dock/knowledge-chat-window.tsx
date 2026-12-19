import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { GripVertical, MessageCircle, Minus } from 'lucide-react'
import type { Conversation } from '../../../rpc/cloud/v1/conversations_pb'
import type { KnowledgeChatTarget } from './knowledge-chat-context'
import { useKnowledgeDockPosition, type KnowledgeDockBubble } from './knowledge-dock-position'
import { ArrowUpRightIcon, ChevronDownIcon, ComposeIcon, PlusIcon } from '../../../shared/ui/openai-icons'
import { SidebarMenu, type SidebarMenuItem } from '../../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../../shared/ui/tooltip'
import './knowledge-chat-window.css'

export function KnowledgeChatWindow({accountId, dock, bubble, visible, target, fileId, conversation, chats, expanded, expand, create, select, openFull, children}: {
  accountId: string
  dock: boolean
  bubble: KnowledgeDockBubble
  visible: boolean
  fileId?: string
  target?: KnowledgeChatTarget
  conversation?: Conversation
  chats: {related: readonly Conversation[]; recent: readonly Conversation[]}
  expanded: boolean
  expand: (expanded: boolean) => void
  create: () => void
  select: (id: string) => void
  openFull: () => void
  children: ReactNode
}) {
  const [menu, setMenu] = useState<{kind: 'chats' | 'position'; anchor: HTMLButtonElement}>()
  const toggle = useRef<HTMLButtonElement>(null)
  const grip = useRef<HTMLButtonElement>(null)
  const restore = useRef<HTMLButtonElement>(null)
  const transferFocus = useRef(false)
  const minimized = dock && bubble.minimized
  const {
    workspaceRef, dockRef, anchor, positions, selectPosition, setMinimized,
    dragging, positionStyle, handleProps, consumeDragClick, bottomSpace,
  } = useKnowledgeDockPosition(accountId, bubble)

  useLayoutEffect(() => {
    if (!transferFocus.current) return
    transferFocus.current = false
    const button = minimized ? restore.current : grip.current
    button?.focus({preventScroll: true})
  }, [minimized])

  useLayoutEffect(() => {
    const main = workspaceRef.current?.parentElement
    if (!fileId || !dock || !main) return
    main.style.setProperty('--file-dock-height', bottomSpace + 'px')
    return () => { main.style.removeProperty('--file-dock-height') }
  }, [fileId, dock, bottomSpace, workspaceRef])

  useEffect(() => {
    setMenu(undefined)
  }, [dock, target?.spaceId, target?.pageId,fileId])

  useEffect(() => {
    if (dragging) setMenu(undefined)
  }, [dragging])

  useEffect(() => {
    const root = target?.editorRoot?.current
    if (!dock || !root || minimized) return
    const fold = (event: Event) => {
      if (event.target instanceof Element && event.target.closest('.wiki-editor-mount .wiki-prose')) expand(false)
    }
    root.addEventListener('focusin', fold)
    root.addEventListener('pointerdown', fold, true)
    return () => {
      root.removeEventListener('focusin', fold)
      root.removeEventListener('pointerdown', fold, true)
    }
  }, [dock, minimized, target?.editorRoot, expand])

  function closeMenu() {
    setMenu(undefined)
  }

  function toggleMinimized() {
    closeMenu()
    transferFocus.current = true
    setMinimized(!minimized)
  }

  function chatItems(items: readonly Conversation[], trigger: HTMLButtonElement): SidebarMenuItem[] {
    return items.map(item => ({id: item.id, label: item.title, checked: conversation?.id === item.id, action: () => {
      closeMenu()
      select(item.id)
      trigger.focus({preventScroll: true})
    }}))
  }

  return <div ref={workspaceRef} className="chat-workspace knowledge-chat-workspace" data-docked={dock} hidden={!visible}>
    <section ref={dockRef} className="knowledge-chat-window"
      role={dock ? 'complementary' : undefined} aria-label={dock ? '聊天快捷窗口' : undefined}
      data-minimized={minimized || undefined} data-expanded={expanded && !minimized} data-anchor={anchor} data-dragging={dragging}
      style={dock ? positionStyle : undefined} onKeyDown={event => {
        if (!dock || minimized || !expanded || menu || dragging || event.key !== 'Escape' || event.defaultPrevented) return
        if (event.currentTarget.querySelector('.composer[data-actions-open="true"], .model-popover, .html-slot[data-expanded]')) return
        event.preventDefault()
        event.stopPropagation()
        expand(false)
        toggle.current?.focus({preventScroll: true})
      }}>
      <header className="knowledge-chat-header" hidden={!dock || minimized}>
        <TooltipButton ref={toggle} className="icon" label={expanded ? '折叠聊天' : '展开聊天'} aria-expanded={expanded}
          onClick={() => expand(!expanded)}>{expanded ? <Minus aria-hidden="true" /> : <PlusIcon />}</TooltipButton>
        <button type="button" className="knowledge-chat-title" aria-label={fileId?'切换文件聊天':'切换空间聊天'} aria-haspopup="menu" title={conversation?.title}
          aria-expanded={menu?.kind === 'chats'} onClick={event => setMenu(menu?.kind === 'chats' ? undefined : {kind: 'chats', anchor: event.currentTarget})}>
          <span>{conversation?.title ?? '新聊天'}</span><ChevronDownIcon />
        </button>
        <TooltipButton className="icon knowledge-chat-open-full" label="在完整聊天中打开" onClick={openFull}><ArrowUpRightIcon /></TooltipButton>
        <button type="button" ref={grip} className="icon knowledge-chat-grip" data-draggable={positions.length > 0}
          aria-label={positions.length ? '移动聊天窗口' : '聊天窗口选项'} aria-haspopup="menu"
          aria-expanded={menu?.kind === 'position'} {...handleProps} onClick={event => {
            if (!consumeDragClick(event.detail)) setMenu(menu?.kind === 'position' ? undefined : {kind: 'position', anchor: event.currentTarget})
          }}><GripVertical aria-hidden="true" /></button>
      </header>
      <div className="knowledge-chat-body" hidden={minimized}>{children}</div>
      {minimized && <TooltipButton ref={restore} className="knowledge-chat-bubble" label="还原聊天窗口" side="above"
        aria-keyshortcuts="ArrowLeft ArrowRight" {...handleProps}
        onClick={event => {
          if (!consumeDragClick(event.detail)) toggleMinimized()
        }} onKeyDown={event => {
          if (dragging || event.altKey || event.metaKey || event.ctrlKey || (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight')) return
          event.preventDefault()
          selectPosition(event.key === 'ArrowLeft' ? 'bottom-left' : 'bottom-right')
        }}><MessageCircle aria-hidden="true" /></TooltipButton>}
    </section>
    {dock && menu?.kind === 'chats' && <SidebarMenu anchor={menu.anchor} label={fileId?'切换文件聊天':'切换空间聊天'} close={closeMenu}
      preferAbove className="knowledge-chat-switcher"
      items={[{id: 'new', label: '新聊天', icon: <ComposeIcon />, action: () => {closeMenu();create()}}]}
      groups={[
        {label: '相关聊天', items: chatItems(chats.related, menu.anchor)},
        {label: '最近聊天', items: chatItems(chats.recent, menu.anchor)},
      ]} />}
    {dock && menu?.kind === 'position' && <SidebarMenu anchor={menu.anchor} label="聊天停靠位置" close={closeMenu} preferAbove
      items={[
        ...positions.map(position => ({id: position.id, label: position.label, checked: position.id === anchor, action: () => {
          selectPosition(position.id)
          closeMenu()
          menu.anchor.focus({preventScroll: true})
        }})),
        {id: 'minimize', label: '最小化', separated: positions.length > 0, action: toggleMinimized},
      ]} />}
  </div>
}
