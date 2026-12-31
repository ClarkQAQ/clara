import { t } from '../../../web/src/shared/i18n'
import { Check } from 'lucide-react'
import type { MouseEvent, ReactNode } from 'react'
import type { CalendarEntry } from '../../../web/src/rpc/cloud/v1/calendar_pb'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import type { CalendarDate } from '../../../web/src/shared/lib/calendar-date'
import { calendarEntryTime } from './calendar-date'
import type { CalendarEntries } from './calendar-views'

export function CalendarTaskCheck({ entry, busy, onClick }: {
  entry: CalendarEntry
  busy: boolean
  onClick: (event: MouseEvent<HTMLButtonElement>) => void
}) {
  const completed = entry.completedAt !== undefined
  return <TooltipButton type="button" className="icon calendar-task-check" aria-pressed={completed} disabled={busy}
    label={t(completed ? 'calendar.incompleteLabel' : 'calendar.completeLabel', { title: entry.data?.title })} onClick={onClick}><Check aria-hidden="true" /></TooltipButton>
}

export function CalendarEntryList({ entries, timezone, open, day, empty, taskControls, inline }: CalendarEntries & {
  day?: CalendarDate
  empty?: string
  inline?: {
    active?: string
    drafts: ReadonlyMap<string, { entry?: CalendarEntry; index: number; saving?: boolean; editor: ReactNode }>
  }
  taskControls?: {
    pending: ReadonlySet<string>
    toggle: (entry: CalendarEntry, trigger: HTMLButtonElement) => void
  }
}) {
  const listed = new Set(entries.map(entry => entry.id))
  const rows = entries.slice()
  if (inline) {
    for (const [id, { entry, index }] of inline.drafts) {
      if (!entry || listed.has(id)) continue
      if (inline.active === id) rows.splice(index, 0, entry)
      else rows.push(entry)
    }
  }
  const newDraft = inline?.drafts.get('')
  return <>
    {!entries.length && inline?.active === undefined && empty && <p className="calendar-empty">{empty}</p>}
    {(rows.length > 0 || !!newDraft) && <ul className="calendar-entry-list">
      {rows.map(entry => {
        const editing = inline?.active === entry.id
        const hidden = !editing && !listed.has(entry.id)
        const draft = inline?.drafts.get(entry.id)
        const time = calendarEntryTime(entry, timezone, day)
        return <li key={entry.id} className="calendar-entry-row" hidden={hidden} data-editing={editing || undefined}
          data-task={(!!taskControls && !editing) || undefined} data-completed={entry.completedAt !== undefined || undefined}>
          {!editing && !hidden && <>
            {taskControls && <CalendarTaskCheck entry={entry} busy={!!draft?.saving || taskControls.pending.has(entry.id)}
              onClick={event => taskControls.toggle(entry, event.currentTarget)} />}
            <button type="button" className="calendar-entry-open" data-entry-id={entry.id}
              onClick={event => open(entry, event.currentTarget)}>
              <strong className="calendar-entry-title">{entry.data?.title}</strong>
              {time && <span className="calendar-entry-time">{time}</span>}
            </button>
          </>}
          {draft?.editor}
        </li>
      })}
      {newDraft && <li className="calendar-entry-row" hidden={inline?.active !== ''} data-editing data-new>{newDraft.editor}</li>}
    </ul>}
  </>
}
