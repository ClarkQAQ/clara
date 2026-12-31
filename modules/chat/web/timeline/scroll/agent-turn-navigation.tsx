import { t } from '../../../../../web/src/shared/i18n'
import { useLayoutEffect, useRef, useState, type KeyboardEvent, type RefObject } from 'react'
import type { AgentTurnGroup } from '../process/agent-turn-groups'
import { getTimelineViewport } from './chat-scroll'
import { TooltipButton } from '../../../../../web/src/shared/ui/tooltip'
import './agent-turn-navigation.css'

type TurnContent = { id: string; elements: Iterable<HTMLElement>; clip: HTMLElement | null }

function readTurnContent(body: Element) {
  const content: TurnContent[] = []
  for (const row of body.querySelectorAll<HTMLElement>('[data-timeline-turn]')) {
    const id = row.dataset.timelineTurn
    if (!id || row.closest('[inert]')) continue
    const elements = row.hasAttribute('data-timeline-message')
      ? row.querySelectorAll<HTMLElement>(':scope > .message-content > .bubble, :scope > .message-content > .message-file')
      : [row]
    content.push({id, elements, clip: row.closest('.timeline-fold-clip')})
  }
  return content
}

function visibleTurns(content: TurnContent[], timeline: HTMLElement) {
  const { top, bottom } = getTimelineViewport(timeline)
  const visible = new Set<string>()
  for (const { id, elements, clip } of content) {
    if (visible.has(id)) continue
    const clipRect = clip?.getBoundingClientRect()
    const clipTop = Math.max(top, clipRect?.top ?? top)
    const clipBottom = Math.min(bottom, clipRect?.bottom ?? bottom)
    for (const element of elements) {
      const rect = element.getBoundingClientRect()
      if (rect.width && Math.min(clipBottom, rect.bottom) > Math.max(clipTop, rect.top)) {
        visible.add(id)
        break
      }
    }
  }
  return visible
}

function revealButtons(navigation: HTMLElement, first: HTMLButtonElement, last = first) {
  const top = first.offsetTop
  const bottom = last.offsetTop + last.offsetHeight
  if (top < navigation.scrollTop || bottom - top > navigation.clientHeight) {
    navigation.scrollTop = top
  } else if (bottom > navigation.scrollTop + navigation.clientHeight) {
    navigation.scrollTop = bottom - navigation.clientHeight
  }
}

function revealVisibleButtons(rail: HTMLElement) {
  if (!rail.clientHeight || rail.matches(':hover') || rail.querySelector('button:focus-visible')) return
  const buttons = rail.querySelectorAll<HTMLButtonElement>('button[data-visible]')
  if (buttons.length) revealButtons(rail, buttons[0], buttons[buttons.length - 1])
}

export function AgentTurnNavigation({ entries, scroll, onJump }: {
  entries: AgentTurnGroup[]
  scroll: RefObject<HTMLDivElement | null>
  onJump: (entry: AgentTurnGroup) => void
}) {
  const navigation = useRef<HTMLElement>(null)
  const [visible, setVisible] = useState<Set<string>>(() => new Set())
  const [focused, setFocused] = useState<string>()
  const tabStop = entries.find(entry => entry.id === focused)?.id ?? entries.find(entry => visible.has(entry.id))?.id ?? entries[0]?.id

  useLayoutEffect(() => {
    const timeline = scroll.current
    const rail = navigation.current
    const body = timeline?.querySelector('.timeline-body')
    const content = timeline?.querySelector('.chat-content')
    if (!timeline || !rail || !body || !content) return

    let frame = 0
    let rows: TurnContent[] | undefined
    const schedule = () => {
      if (frame) return
      frame = requestAnimationFrame(() => {
        frame = 0
        if (!rail.clientHeight) return
        rows ??= readTurnContent(body)
        const next = visibleTurns(rows, timeline)
        setVisible(previous => previous.size === next.size && [...next].every(id => previous.has(id)) ? previous : next)
      })
    }

    const resize = new ResizeObserver(changes => {
      if (changes.some(change => change.target === rail)) revealVisibleButtons(rail)
      schedule()
    })
    for (const node of [timeline, rail, body, content]) resize.observe(node)
    const mutation = new MutationObserver(changes => {
      if (changes.some(change => change.type !== 'characterData')) rows = undefined
      schedule()
    })
    mutation.observe(body, {subtree: true, childList: true, characterData: true, attributes: true, attributeFilter: ['data-timeline-turn', 'inert']})
    timeline.addEventListener('scroll', schedule, {passive: true})
    schedule()
    return () => {
      timeline.removeEventListener('scroll', schedule)
      mutation.disconnect()
      resize.disconnect()
      cancelAnimationFrame(frame)
    }
  }, [scroll])

  useLayoutEffect(() => {
    const rail = navigation.current
    if (rail) revealVisibleButtons(rail)
  }, [entries, visible])

  function moveFocus(event: KeyboardEvent<HTMLElement>) {
    const current = event.target
    if (!(current instanceof HTMLButtonElement)) return
    const rail = event.currentTarget
    let target: Element | null
    switch (event.key) {
      case 'ArrowUp': target = current.previousElementSibling; break
      case 'ArrowDown': target = current.nextElementSibling; break
      case 'Home': target = rail.firstElementChild; break
      case 'End': target = rail.lastElementChild; break
      default: return
    }
    event.preventDefault()
    if (!(target instanceof HTMLButtonElement)) return
    target.focus({preventScroll: true})
    revealButtons(rail, target)
  }

  return <nav className="turn-navigation" ref={navigation} aria-label={t('chat.navigation.turns')} onKeyDown={moveFocus} onBlur={event => {
    if (!event.currentTarget.contains(event.relatedTarget)) setFocused(undefined)
  }}>
    {entries.map((entry, index) => {
      const label = t('chat.navigation.jump', { turn: index + 1 })
      return <TooltipButton key={entry.id} label={label} tooltip={entry.prompt || label}
        tooltipDetail={entry.reply} side="right" tabIndex={entry.id === tabStop ? 0 : -1}
        data-turn-id={entry.id} data-visible={visible.has(entry.id) ? '' : undefined}
        onFocus={() => setFocused(entry.id)} onClick={() => onJump(entry)}>
        <span aria-hidden="true" />
      </TooltipButton>
    })}
  </nav>
}
