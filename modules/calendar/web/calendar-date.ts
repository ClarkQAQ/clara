import { Intl } from '@js-temporal/polyfill'
import { locale, t } from '../../../web/src/shared/i18n'
import type { CalendarEntry } from '../../../web/src/rpc/cloud/v1/calendar_pb'
import { accountInstant } from '../../../web/src/shared/lib/account-time'
import { calendarDate, calendarDateLabel, calendarMonthLabel, calendarMonthRange, firstOfWeek, type CalendarDate } from '../../../web/src/shared/lib/calendar-date'

export type CalendarView = 'day' | 'week' | 'month' | 'year'

export const calendarHours = Array.from({ length: 24 }, (_, hour) => hour)

export function calendarShift(date: CalendarDate, view: CalendarView, direction: number) {
  switch (view) {
    case 'day': return date.add({ days: direction })
    case 'week': return date.add({ weeks: direction })
    case 'month': return date.add({ months: direction })
    case 'year': return date.add({ years: direction })
  }
}

export function calendarReminderDateOptions(today: CalendarDate) {
  const nextWeek = firstOfWeek(today).add({ weeks: 1 })
  return [
    { id: 'today', label: t('common.today'), date: today },
    { id: 'tomorrow', label: t('common.tomorrow'), date: today.add({ days: 1 }) },
    { id: 'next-weekend', label: t('calendar.nextWeekend'), date: nextWeek.add({ days: 5 }) },
    { id: 'next-week', label: t('calendar.nextWeek'), date: nextWeek },
  ]
}

export function calendarRange(date: CalendarDate, view: CalendarView) {
  switch (view) {
    case 'day': return { from: date, until: date.add({ days: 1 }) }
    case 'week': {
      const from = firstOfWeek(date)
      return { from, until: from.add({ weeks: 1 }) }
    }
    case 'month': return calendarMonthRange(date)
    case 'year': {
      const from = date.with({ month: 1, day: 1 })
      return { from, until: from.add({ years: 1 }) }
    }
  }
}

export function calendarViewLabel(date: CalendarDate, view: CalendarView) {
  if (view === 'year') return date.toLocaleString(locale(), { year: 'numeric' })
  if (view === 'month') return calendarMonthLabel(date, true)
  if (view === 'day') return calendarDateLabel(date, true)
  const { from, until } = calendarRange(date, 'week')
  const last = until.subtract({ days: 1 })
  if (locale() === 'zh-CN') return calendarDateLabel(from, true) + ' – ' + calendarDateLabel(last, last.year !== from.year)
  return new Intl.DateTimeFormat(locale(), { year: 'numeric', month: 'short', day: 'numeric' }).formatRange(from, last)
}

export function calendarTimeLabel(value: bigint, timezone: string) {
  return accountInstant(value, timezone).toPlainTime().toString({ smallestUnit: 'minute' })
}

export function calendarEntryTime(entry: CalendarEntry, timezone: string, day?: CalendarDate) {
  const timing = entry.data?.timing?.value
  switch (timing?.case) {
    case 'dueDate': return day ? t('calendar.dueToday') : t('calendar.due', { date: calendarDateLabel(calendarDate(timing.value)) })
    case 'dueAt': {
      const time = calendarTimeLabel(timing.value, timezone)
      return day ? time : calendarDateLabel(accountInstant(timing.value, timezone).toPlainDate()) + ' ' + time
    }
  }
}

export function calendarEntriesByDay(entries: CalendarEntry[], days: CalendarDate[], timezone: string) {
  const byDay = new Map(days.map(day => [day.toString(), [] as CalendarEntry[]]))
  for (const entry of entries) {
    const timing = entry.data?.timing?.value
    if (timing?.case === 'dueDate') byDay.get(timing.value)?.push(entry)
    if (timing?.case === 'dueAt') byDay.get(accountInstant(timing.value, timezone).toPlainDate().toString())?.push(entry)
  }
  for (const items of byDay.values()) items.sort((a, b) => {
    const first = a.data?.timing?.value
    const second = b.data?.timing?.value
    if (first?.case === 'dueAt' && second?.case === 'dueAt') return Number(first.value - second.value)
    return Number(first?.case === 'dueAt') - Number(second?.case === 'dueAt')
  })
  return byDay
}

export function calendarAllDay(entry: CalendarEntry) {
  return entry.data?.timing?.value.case === 'dueDate'
}

export type CalendarTile = { entry: CalendarEntry; day: number; row: number }

export function calendarMonthTiles(days: CalendarDate[], byDay: Map<string, CalendarEntry[]>, rows: number) {
  const tiles: CalendarTile[] = []
  const overflow = days.map((day, index) => {
    const entries = byDay.get(day.toString()) ?? []
    entries.slice(0, rows).forEach((entry, row) => tiles.push({ entry, day: index, row }))
    return Math.max(0, entries.length - rows)
  })
  return { tiles, overflow }
}

export type CalendarTimedTile = { entry: CalendarEntry; start: number; end: number; column: number; columns: number }

export function calendarWallMinute(value: bigint | number, timezone: string) {
  const time = accountInstant(value, timezone)
  return time.hour * 60 + time.minute + time.second / 60
}

export function calendarTimedTiles(day: CalendarDate, entries: CalendarEntry[], timezone: string) {
  const intervals = entries.flatMap(entry => {
    const timing = entry.data?.timing?.value
    if (timing?.case !== 'dueAt' || !accountInstant(timing.value, timezone).toPlainDate().equals(day)) return []
    const start = Math.min(1410, calendarWallMinute(timing.value, timezone))
    return [{ entry, start, end: start + 30 }]
  }).sort((a, b) => a.start - b.start)
  const tiles: CalendarTimedTile[] = []
  let columns: number[] = []
  let cluster: CalendarTimedTile[] = []
  let clusterEnd = 0
  for (const interval of intervals) {
    if (interval.start >= clusterEnd) {
      for (const tile of cluster) tile.columns = columns.length
      columns = []
      cluster = []
    }
    let column = columns.findIndex(end => end <= interval.start)
    if (column < 0) column = columns.length
    columns[column] = interval.end
    clusterEnd = Math.max(clusterEnd, interval.end)
    const tile = { ...interval, column, columns: 1 }
    tiles.push(tile)
    cluster.push(tile)
  }
  for (const tile of cluster) tile.columns = columns.length
  return tiles
}
