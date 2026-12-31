import { t } from '../../../../web/src/shared/i18n'
import type { MessageInitShape } from '@bufbuild/protobuf'
import { CalendarDays } from 'lucide-react'
import { useId, useLayoutEffect, useRef, useState } from 'react'
import { CalendarEntryDataSchema, type CalendarEntry } from '../../../../web/src/rpc/cloud/v1/calendar_pb'
import { DateTimePicker } from '../../../../web/src/shared/ui/date/date-time-picker'
import { SidebarMenu, type SidebarMenuItem } from '../../../../web/src/shared/ui/sidebar-menu'
import { accountLocalInput, parseAccountLocalTime } from '../../../../web/src/shared/lib/account-time'
import { calendarDate, calendarDateLabel, calendarToday } from '../../../../web/src/shared/lib/calendar-date'
import { calendarReminderDateOptions } from '../calendar-date'

type EntryData = MessageInitShape<typeof CalendarEntryDataSchema>

export type CalendarDraft = {
  defaultDueDate?: boolean
  date: string
  timezone: string
  entry?: CalendarEntry
}

function draftTiming({ date, timezone, entry, defaultDueDate }: CalendarDraft) {
  const timing = entry?.data?.timing?.value
  if (timing?.case === 'dueAt') {
    const [date, time] = accountLocalInput(timing.value, timezone).split('T')
    return { date, time, dueAt: timing.value }
  }
  return { date: timing?.case === 'dueDate' ? timing.value : defaultDueDate && !entry ? date : '', time: '' }
}

export function useReminderTiming(draft: CalendarDraft, inline: boolean, visible: boolean, busy: boolean) {
  const [original] = useState(() => draftTiming(draft))
  const [date, setDate] = useState(original.date)
  const [time, setTime] = useState(original.time)
  const [dateMenu, setDateMenu] = useState<HTMLButtonElement | null>(null)
  const [customDate, setCustomDate] = useState(false)
  const dateButton = useRef<HTMLButtonElement>(null)
  const dateField = useRef<HTMLInputElement>(null)
  const dateFields = useRef<HTMLDivElement>(null)
  const dateMenuId = useId()

  useLayoutEffect(() => {
    if (!visible) setDateMenu(null)
  }, [visible])

  useLayoutEffect(() => {
    if (customDate) dateField.current?.focus()
  }, [customDate])

  function dismissDateMenu() {
    if (!dateMenu && !dateFields.current?.contains(document.activeElement)) return false
    setDateMenu(null)
    dateButton.current?.focus({ preventScroll: true })
    return true
  }

  function chooseDate(value: string) {
    setDate(value)
    if (!value) setTime('')
    setCustomDate(false)
    setDateMenu(null)
    dateButton.current?.focus({ preventScroll: true })
  }

  function chooseCustomDate() {
    setDateMenu(null)
    if (!date) setDate(draft.date)
    if (customDate) dateField.current?.focus()
    else setCustomDate(true)
  }

  function timing(): EntryData['timing'] {
    if (!date) return undefined
    if (!time) return { value: { case: 'dueDate', value: calendarDate(date).toString() } }
    return { value: { case: 'dueAt', value: parseAccountLocalTime(date + 'T' + time, draft.timezone, original.dueAt) } }
  }

  const dateLabel = date ? [calendarDateLabel(calendarDate(date), true), time].filter(Boolean).join(' ') : t('calendar.addDate')
  const menuItems: SidebarMenuItem[] = !dateMenu || !visible ? [] : [
    { id: 'none', label: t('calendar.none'), icon: <CalendarDays aria-hidden="true" />, action: () => chooseDate('') },
    ...calendarReminderDateOptions(calendarDate(calendarToday(draft.timezone))).map(option => ({
      id: option.id, label: option.label, description: option.date.toString(),
      icon: <CalendarDays aria-hidden="true" />, action: () => chooseDate(option.date.toString()),
    })),
    { id: 'custom', label: t('calendar.custom'), separated: true, icon: <CalendarDays aria-hidden="true" />, action: chooseCustomDate },
  ]
  const fields = <>
    <div className="calendar-reminder-tools">
      <button type="button" className="chip calendar-reminder-date" ref={dateButton} aria-haspopup="menu"
        aria-expanded={!!dateMenu && visible} aria-controls={dateMenu && visible ? dateMenuId : undefined} disabled={busy}
        onClick={event => setDateMenu(dateMenu ? null : event.currentTarget)} onKeyDown={event => {
          if (event.key === 'ArrowDown' && !dateMenu) {
            event.preventDefault()
            setDateMenu(event.currentTarget)
          }
        }}><CalendarDays aria-hidden="true" />{dateLabel}</button>
      {dateMenu && visible && <SidebarMenu anchor={dateMenu} close={() => setDateMenu(null)} id={dateMenuId} label={t('calendar.dueDate')}
        items={menuItems} className="calendar-date-menu" clipWithin={inline ? '.calendar-collection' : '.dialog-content'}
        portal={dateMenu.closest('dialog') ?? undefined} />}
    </div>
    {customDate && <div className="calendar-reminder-custom-date" ref={dateFields}>
      <DateTimePicker mode="date" label={t('calendar.date')} ref={dateField} timezone={draft.timezone} value={date}
        onChange={setDate} required disabled={busy || !visible} />
      <DateTimePicker mode="time" label={t('calendar.time')} timezone={draft.timezone}
        value={time} onChange={setTime} disabled={busy || !visible} />
    </div>}
  </>

  return { fields, timing, dismissDateMenu }
}
