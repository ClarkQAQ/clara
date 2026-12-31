import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { GripVertical, MessageCircle, Minus } from 'lucide-react'
import type { Conversation } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import type { KnowledgeChatTarget } from './knowledge-chat-context'
import { useKnowledgeDockPosition, type KnowledgeDockBubble } from './knowledge-dock-position'
import { ArrowUpRightIcon, ChevronDownIcon, ComposeIcon, PlusIcon } from '../../../../web/src/shared/ui/openai-icons'
import { SidebarMenu, type SidebarMenuItem } from '../../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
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
  }, [dock, target?.pageId, target?.record, fileId])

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
      role={dock ? 'complementary' : undefined} aria-label={dock ? t('knowledge.dock') : undefined}
      data-minimized={minimized || undefined} data-expanded={expanded && !minimized} data-anchor={anchor} data-dragging={dragging}
      style={dock ? positionStyle : undefined} onKeyDown={event => {
        if (!dock || minimized || !expanded || menu || dragging || event.key !== 'Escape' || event.defaultPrevented) return
        if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return
        if (event.currentTarget.querySelector('.composer[data-actions-open="true"], .model-popover, .html-slot[data-expanded]')) return
        event.preventDefault()
        event.stopPropagation()
        expand(false)
        toggle.current?.focus({preventScroll: true})
      }}>
      <header className="knowledge-chat-header" hidden={!dock || minimized}>
        <TooltipButton ref={toggle} className="icon" label={expanded ? t('knowledge.collapse') : t('knowledge.expand')} aria-expanded={expanded}
          onClick={() => expand(!expanded)}>{expanded ? <Minus aria-hidden="true" /> : <PlusIcon />}</TooltipButton>
        <button type="button" className="knowledge-chat-title" aria-label={fileId ? t('knowledge.switchFile') : target?.record ? t('chat.switchRecord') : t('knowledge.switchPage')} aria-haspopup="menu" title={conversation?.title}
          aria-expanded={menu?.kind === 'chats'} onClick={event => setMenu(menu?.kind === 'chats' ? undefined : {kind: 'chats', anchor: event.currentTarget})}>
          <span>{conversation?.title ?? t('app.newChat')}</span><ChevronDownIcon />
        </button>
        <TooltipButton className="icon knowledge-chat-open-full" label={t('knowledge.openChat')} onClick={openFull}><ArrowUpRightIcon /></TooltipButton>
        <button type="button" ref={grip} className="icon knowledge-chat-grip" data-draggable={positions.length > 0}
          aria-label={positions.length ? t('knowledge.move') : t('knowledge.options')} aria-haspopup="menu"
          aria-expanded={menu?.kind === 'position'} {...handleProps} onClick={event => {
            if (!consumeDragClick(event.detail)) setMenu(menu?.kind === 'position' ? undefined : {kind: 'position', anchor: event.currentTarget})
          }}><GripVertical aria-hidden="true" /></button>
      </header>
      <div className="knowledge-chat-body" hidden={minimized}>{children}</div>
      {minimized && <TooltipButton ref={restore} className="knowledge-chat-bubble" label={t('knowledge.restore')} side="above"
        aria-keyshortcuts="ArrowLeft ArrowRight" {...handleProps}
        onClick={event => {
          if (!consumeDragClick(event.detail)) toggleMinimized()
        }} onKeyDown={event => {
          if (dragging || event.altKey || event.metaKey || event.ctrlKey || (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight')) return
          event.preventDefault()
          selectPosition(event.key === 'ArrowLeft' ? 'bottom-left' : 'bottom-right')
        }}><MessageCircle aria-hidden="true" /></TooltipButton>}
    </section>
    {dock && menu?.kind === 'chats' && <SidebarMenu anchor={menu.anchor} label={fileId ? t('knowledge.switchFile') : target?.record ? t('chat.switchRecord') : t('knowledge.switchPage')} close={closeMenu}
      preferAbove className="knowledge-chat-switcher"
      items={[{id: 'new', label: t('app.newChat'), icon: <ComposeIcon />, action: () => {closeMenu();create()}}]}
      groups={[
        {label: t('knowledge.related'), items: chatItems(chats.related, menu.anchor)},
        {label: t('knowledge.recent'), items: chatItems(chats.recent, menu.anchor)},
      ]} />}
    {dock && menu?.kind === 'position' && <SidebarMenu anchor={menu.anchor} label={t('knowledge.position')} close={closeMenu} preferAbove
      items={[
        ...positions.map(position => ({id: position.id, label: position.label, checked: position.id === anchor, action: () => {
          selectPosition(position.id)
          closeMenu()
          menu.anchor.focus({preventScroll: true})
        }})),
        {id: 'minimize', label: t('knowledge.minimize'), separated: positions.length > 0, action: toggleMinimized},
      ]} />}
  </div>
}
