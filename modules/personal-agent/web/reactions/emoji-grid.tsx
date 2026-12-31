import { locale, t } from '../../../../web/src/shared/i18n'
import { useState, type KeyboardEvent, type RefObject } from 'react'
import { usePersonalAgentName } from '../personal-agent-name'
import { type EmojiEntry } from './reaction-catalog'

export function EmojiGrid({label, items, grid, recommended, userEmoji, claraEmoji, select}: {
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

export function EmojiButton({entry, userEmoji, claraEmoji, select, tabIndex, onFocus}: {
  entry: EmojiEntry; userEmoji?: string; claraEmoji?: string; select: (emoji: string) => void; tabIndex?: number; onFocus?: () => void
}) {
  const personalAgentName = usePersonalAgentName()
  const owned = entry.emoji === userEmoji
  const name = locale() === 'en' ? entry.keywords[0] ?? entry.name : entry.name
  const description = (owned ? t('personal.reactions.removeOwn', { emoji: name }) : name) + (entry.emoji === claraEmoji ? t('personal.reactions.alsoAdded', { name: personalAgentName }) : '')
  return <button type="button" className="clara-reaction-emoji" aria-label={description} title={description} aria-pressed={owned}
    tabIndex={tabIndex} onFocus={onFocus} onClick={() => select(entry.emoji)}><span aria-hidden="true">{entry.emoji}</span></button>
}

export function moveAmongReactions(event: KeyboardEvent<HTMLDivElement>, columns: number) {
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
