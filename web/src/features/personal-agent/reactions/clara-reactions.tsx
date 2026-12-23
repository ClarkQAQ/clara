import { t } from '../../../shared/i18n'
import { useLayoutEffect, useRef, useState, type RefObject } from 'react'
import { FaceSlightlySmilingPlus } from 'lucide-react'
import { usePersonalAgentName } from '../personal-agent-name'
import './clara-reactions.css'
import { EmojiLibrary } from './emoji-library'
import { moveAmongReactions, EmojiButton } from './emoji-grid'
import { quickReactions } from './reaction-catalog'

export type ClaraReactionProps = {
  userEmoji?: string; claraEmoji?: string; onSelect: (emoji: string) => void
  open: boolean; onOpenChange: (open: boolean) => void; disabled?: boolean; recentKey?: string
}

export function ClaraReactionPicker({messageId, anchor, userEmoji, claraEmoji, recentKey, onOpenChange, onSelect}: ClaraReactionProps & {
  messageId: string; anchor: RefObject<HTMLButtonElement | null>
}) {
  const popup = useRef<HTMLDivElement>(null)
  const openChangeRef = useRef(onOpenChange)
  const [expanded, setExpanded] = useState(false)
  openChangeRef.current = onOpenChange

  useLayoutEffect(() => {
    const panel = popup.current
    const trigger = anchor.current
    if (!panel || !trigger) return
    const bubble = trigger.closest('.message')?.querySelector('[data-message-bubble]') ?? trigger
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
      if (!panel?.contains(target) && !trigger?.contains(target)) openChangeRef.current(false)
    }

    function escape(event: globalThis.KeyboardEvent) {
      if (event.key !== 'Escape' || event.isComposing) return
      event.preventDefault()
      event.stopPropagation()
      openChangeRef.current(false)
      trigger?.focus({preventScroll: true})
    }

    const visibility = new IntersectionObserver(([entry]) => {
      if (!entry.isIntersecting) openChangeRef.current(false)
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
    onOpenChange(false)
    anchor.current?.focus({preventScroll: true})
    onSelect(emoji === userEmoji ? '' : emoji)
  }

  return <div ref={popup} popover="manual" className="clara-reaction-picker" role="dialog" aria-label={t('chat.message.react')}
    data-reaction-message={messageId} data-expanded={expanded} onBlur={event => {
      if (event.relatedTarget instanceof Node && !event.currentTarget.contains(event.relatedTarget) && !anchor.current?.contains(event.relatedTarget)) onOpenChange(false)
    }}>
    {expanded ? <EmojiLibrary userEmoji={userEmoji} claraEmoji={claraEmoji} recentKey={recentKey} select={choose} back={() => setExpanded(false)} /> :
      <div className="clara-reaction-quick" role="group" aria-label={t('personal.reactions.quick')} onKeyDown={event => moveAmongReactions(event, 0)}>
        {quickReactions.map(entry => <EmojiButton key={entry.emoji} entry={entry} userEmoji={userEmoji} claraEmoji={claraEmoji} select={choose} />)}
        <button type="button" aria-label={t('personal.reactions.more')} title={t('personal.reactions.more')} onClick={() => setExpanded(true)}><FaceSlightlySmilingPlus aria-hidden="true" /></button>
      </div>}
  </div>
}

export function ClaraReactionBadges({userEmoji, claraEmoji, onRemove, disabled}: {
  userEmoji?: string; claraEmoji?: string; onRemove?: () => void; disabled?: boolean
}) {
  const personalAgentName = usePersonalAgentName()
  if (!userEmoji && !claraEmoji) return null
  return <div className="clara-reaction-badges">
    {userEmoji && (onRemove ? <button type="button" data-actor="user" aria-label={t('personal.reactions.remove', { emoji: userEmoji })} title={t('personal.reactions.remove', { emoji: userEmoji })}
      disabled={disabled} onClick={onRemove}><span aria-hidden="true">{userEmoji}</span></button> :
      <span role="img" aria-label={t('personal.reactions.yours', { emoji: userEmoji })} title={t('personal.reactions.yours', { emoji: userEmoji })} data-actor="user">{userEmoji}</span>)}
    {claraEmoji && <span role="img" aria-label={t('personal.reactions.agent', { name: personalAgentName, emoji: claraEmoji })} title={t('personal.reactions.agent', { name: personalAgentName, emoji: claraEmoji })} data-actor="clara">{claraEmoji}</span>}
  </div>
}
