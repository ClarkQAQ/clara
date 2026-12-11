import { Temporal } from '@js-temporal/polyfill'
import { accountInstant as calendarInstant } from './account-time'
import type { CalendarEntry } from './rpc/cloud/v1/calendar_pb'

export { calendarInstant }
export { accountLocalInput as calendarLocalInput, parseAccountLocalTime as calendarParseLocal } from './account-time'

export type CalendarView = 'day' | 'week' | 'month' | 'year'
export type CalendarDate = Temporal.PlainDate

export const calendarWeekdays = ['一', '二', '三', '四', '五', '六', '日']
export const calendarHours = Array.from({ length: 24 }, (_, hour) => hour)

export function calendarToday(timezone: string) {
  return Temporal.Now.plainDateISO(timezone).toString()
}

export function calendarDate(value: string) {
  return Temporal.PlainDate.from(value)
}

export function calendarShift(date: CalendarDate, view: CalendarView, direction: number) {
  switch (view) {
    case 'day': return date.add({ days: direction })
    case 'week': return date.add({ weeks: direction })
    case 'month': return date.add({ months: direction })
    case 'year': return date.add({ years: direction })
  }
}

function firstOfWeek(date: CalendarDate) {
  return date.subtract({ days: date.dayOfWeek - 1 })
}

export function calendarReminderDateOptions(today: CalendarDate) {
  const nextWeek = firstOfWeek(today).add({ weeks: 1 })
  return [
    { id: 'today', label: '今天', date: today },
    { id: 'tomorrow', label: '明天', date: today.add({ days: 1 }) },
    { id: 'next-weekend', label: '下周末', date: nextWeek.add({ days: 5 }) },
    { id: 'next-week', label: '下周', date: nextWeek },
  ]
}

export function calendarRange(date: CalendarDate, view: CalendarView) {
  switch (view) {
    case 'day': return { from: date, until: date.add({ days: 1 }) }
    case 'week': {
      const from = firstOfWeek(date)
      return { from, until: from.add({ weeks: 1 }) }
    }
    case 'month': {
      const from = firstOfWeek(date.with({ day: 1 }))
      const last = date.with({ day: date.daysInMonth })
      return { from, until: last.add({ days: 8 - last.dayOfWeek }) }
    }
    case 'year': {
      const from = date.with({ month: 1, day: 1 })
      return { from, until: from.add({ years: 1 }) }
    }
  }
}

export function calendarDays(from: CalendarDate, count: number) {
  return Array.from({ length: count }, (_, index) => from.add({ days: index }))
}

export function calendarMonthWeeks(date: CalendarDate) {
  const { from, until } = calendarRange(date, 'month')
  return Array.from({ length: from.until(until).days / 7 }, (_, index) => calendarDays(from.add({ weeks: index }), 7))
}

export function calendarDateLabel(date: CalendarDate, includeYear = false) {
  return (includeYear ? date.year + '年' : '') + date.month + '月' + date.day + '日'
}

export function calendarViewLabel(date: CalendarDate, view: CalendarView) {
  if (view === 'year') return date.year + '年'
  if (view === 'month') return date.year + '年' + date.month + '月'
  if (view === 'day') return calendarDateLabel(date, true)
  const { from, until } = calendarRange(date, 'week')
  const last = until.subtract({ days: 1 })
  return calendarDateLabel(from, true) + ' – ' + calendarDateLabel(last, last.year !== from.year)
}

export function calendarTimeLabel(value: bigint, timezone: string) {
  return calendarInstant(value, timezone).toPlainTime().toString({ smallestUnit: 'minute' })
}

export function calendarEntryTime(entry: CalendarEntry, timezone: string, day?: CalendarDate) {
  const timing = entry.data?.timing?.value
  switch (timing?.case) {
    case 'dueDate': return day ? '当天到期' : calendarDateLabel(calendarDate(timing.value)) + '到期'
    case 'dueAt': {
      const time = calendarTimeLabel(timing.value, timezone)
      return day ? time : calendarDateLabel(calendarInstant(timing.value, timezone).toPlainDate()) + ' ' + time
    }
  }
}

export function calendarEntriesByDay(entries: CalendarEntry[], days: CalendarDate[], timezone: string) {
  const byDay = new Map(days.map(day => [day.toString(), [] as CalendarEntry[]]))
  for (const entry of entries) {
    const timing = entry.data?.timing?.value
    if (timing?.case === 'dueDate') byDay.get(timing.value)?.push(entry)
    if (timing?.case === 'dueAt') byDay.get(calendarInstant(timing.value, timezone).toPlainDate().toString())?.push(entry)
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
  const time = calendarInstant(value, timezone)
  return time.hour * 60 + time.minute + time.second / 60
}

export function calendarTimedTiles(day: CalendarDate, entries: CalendarEntry[], timezone: string) {
  const intervals = entries.flatMap(entry => {
    const timing = entry.data?.timing?.value
    if (timing?.case !== 'dueAt' || !calendarInstant(timing.value, timezone).toPlainDate().equals(day)) return []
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
