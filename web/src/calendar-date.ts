import { Temporal } from '@js-temporal/polyfill'
import { DisplayError } from './errors'
import { CalendarEntryKind, type CalendarEntry } from './rpc/clara/v1/calendar_pb'

export type CalendarView = 'day' | 'week' | 'month' | 'year'
export type CalendarSection = 'calendar' | 'tasks'
export type CalendarDate = Temporal.PlainDate

export const calendarDefaultTimezone = 'Asia/Shanghai'
export const calendarWeekdays = ['一', '二', '三', '四', '五', '六', '日']
export const calendarHours = Array.from({ length: 24 }, (_, hour) => hour)
const minuteMs = 60_000
const dayMs = 1440 * minuteMs

export function supportsCalendarTimezone(timezone: string) {
  try {
    new Intl.DateTimeFormat('zh-CN', { timeZone: timezone })
    return true
  } catch {
    return false
  }
}

export function calendarToday(timezone: string) {
  return Temporal.Now.plainDateISO(timezone).toString()
}

export function calendarDate(value: string) {
  return Temporal.PlainDate.from(value)
}

export function calendarInstant(value: bigint | number, timezone: string) {
  return Temporal.Instant.fromEpochMilliseconds(Number(value)).toZonedDateTimeISO(timezone)
}

export function calendarLocalInput(value: bigint | number, timezone: string) {
  return calendarInstant(value, timezone).toPlainDateTime().toString({ smallestUnit: 'minute' })
}

export function calendarParseLocal(value: string, timezone: string, original?: bigint) {
  if (original !== undefined && calendarLocalInput(original, timezone) === value) return original
  const input = Temporal.PlainDateTime.from(value)
  const instant = input.toZonedDateTime(timezone, { disambiguation: 'earlier' })
  if (!input.equals(instant.toPlainDateTime())) throw new DisplayError('所选时刻因夏令时切换而不存在，请选择其他时间。')
  return BigInt(instant.epochMilliseconds)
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
    case 'allDayEvent': return day || timing.value.startDate === calendarDate(timing.value.endDate).subtract({ days: 1 }).toString()
      ? '全天'
      : '全天 · ' + calendarDateLabel(calendarDate(timing.value.startDate)) + ' – ' + calendarDateLabel(calendarDate(timing.value.endDate).subtract({ days: 1 }))
    case 'dueDate': return day ? '当天到期' : calendarDateLabel(calendarDate(timing.value)) + '到期'
    case 'dueAt': {
      const time = calendarTimeLabel(timing.value, timezone)
      return day ? time : calendarDateLabel(calendarInstant(timing.value, timezone).toPlainDate()) + ' ' + time
    }
    case 'timedEvent': {
      const { startAt, endAt } = timing.value
      if (startAt === undefined || endAt === undefined) return
      const start = calendarInstant(startAt, timezone)
      if (!day) return calendarDateLabel(start.toPlainDate()) + ' ' + calendarTimeLabel(startAt, timezone)
      const windows = calendarDayWindows([day], timezone).get(day.toString()) ?? []
      return calendarClippedIntervals(Number(startAt), Number(endAt), windows).map(interval => {
        const first = calendarTimeLabel(BigInt(interval.from), timezone)
        const end = calendarInstant(interval.until, timezone)
        const last = end.toPlainDate().equals(day) ? end.toPlainTime().toString({ smallestUnit: 'minute' }) : '24:00'
        return first + ' – ' + last
      }).join('，')
    }
  }
}

type CalendarWindow = { from: number; until: number }

function calendarDayWindows(days: CalendarDate[], timezone: string) {
  if (!days.length) return new Map<string, CalendarWindow[]>()
  const civilStarts = days.map(day => day.toZonedDateTime('UTC').epochMilliseconds)
  const stop = civilStarts.at(-1)! + dayMs * 3
  const zones: Array<CalendarWindow & { offset: number }> = []
  for (let from = civilStarts[0] - dayMs * 2; from < stop;) {
    const local = calendarInstant(from, timezone)
    const change = local.getTimeZoneTransition('next')
    const until = Math.min(change?.epochMilliseconds ?? stop, stop)
    zones.push({ from, until, offset: local.offsetNanoseconds / 1_000_000 })
    from = until
  }
  return new Map(days.map((day, index) => {
    const windows: CalendarWindow[] = []
    const civil = civilStarts[index]
    for (const zone of zones) {
      const from = Math.max(zone.from, civil - zone.offset)
      const until = Math.min(zone.until, civil + dayMs - zone.offset)
      if (until <= from) continue
      const previous = windows.at(-1)
      if (previous?.until === from) previous.until = until
      else windows.push({ from, until })
    }
    return [day.toString(), windows]
  }))
}

function calendarClippedIntervals(start: number, end: number, windows: CalendarWindow[]) {
  return windows.flatMap(window => {
    const from = Math.max(start, window.from)
    const until = Math.min(end, window.until)
    return from < until ? [{ from, until }] : []
  })
}

export function calendarEntriesByDay(entries: CalendarEntry[], days: CalendarDate[], timezone: string) {
  const windows = calendarDayWindows(days, timezone)
  const normalized = entries.map(entry => {
    const timing = entry.data?.timing?.value
    const start = timing?.case === 'dueAt' ? timing.value : timing?.case === 'timedEvent' ? timing.value.startAt : undefined
    return { entry, timing, start }
  }).sort((a, b) => {
    if (a.start === undefined) return b.start === undefined ? Number(calendarIsTask(a.entry)) - Number(calendarIsTask(b.entry)) : -1
    if (b.start === undefined) return 1
    return Number(a.start - b.start)
  })
  return new Map(days.map(day => {
    const key = day.toString()
    const dayWindows = windows.get(key) ?? []
    const visible = normalized.filter(({ timing }) => {
      switch (timing?.case) {
        case 'allDayEvent': return timing.value.startDate <= key && key < timing.value.endDate
        case 'dueDate': return timing.value === key
        case 'dueAt': return dayWindows.some(window => window.from <= Number(timing.value) && Number(timing.value) < window.until)
        case 'timedEvent': {
          const { startAt, endAt } = timing.value
          return startAt !== undefined && endAt !== undefined && endAt > startAt &&
            dayWindows.some(window => Number(startAt) < window.until && Number(endAt) > window.from)
        }
        default: return false
      }
    }).map(({ entry }) => entry)
    return [key, visible]
  }))
}

export function calendarAllDay(entry: CalendarEntry) {
  const timing = entry.data?.timing?.value.case
  return timing === 'allDayEvent' || timing === 'dueDate'
}

export function calendarIsTask(entry: CalendarEntry) {
  return entry.data?.kind === CalendarEntryKind.TASK
}

export type CalendarTile = { entry: CalendarEntry; left: number; right: number; row: number }

export function calendarMonthTiles(days: CalendarDate[], byDay: Map<string, CalendarEntry[]>, rows: number) {
  const spans: Array<Omit<CalendarTile, 'row'>> = []
  const seen = new Map<string, Omit<CalendarTile, 'row'>>()
  days.forEach((day, index) => {
    for (const entry of byDay.get(day.toString()) ?? []) {
      const previous = seen.get(entry.id)
      if (previous?.right === index) previous.right++
      else {
        const span = { entry, left: index, right: index + 1 }
        spans.push(span)
        seen.set(entry.id, span)
      }
    }
  })
  spans.sort((a, b) =>
    Number(calendarAllDay(b.entry)) - Number(calendarAllDay(a.entry)) ||
    a.left - b.left || (b.right - b.left) - (a.right - a.left))
  const taken = Array.from({ length: rows }, () => Array.from({ length: days.length }, () => false))
  const overflow = days.map(() => 0)
  const tiles: CalendarTile[] = []
  for (const span of spans) {
    const row = taken.findIndex(slots => !slots.slice(span.left, span.right).some(Boolean))
    if (row >= 0) {
      taken[row].fill(true, span.left, span.right)
      tiles.push({ ...span, row })
    } else {
      for (let day = span.left; day < span.right; day++) overflow[day]++
    }
  }
  return { tiles, overflow }
}

export type CalendarTimedTile = { entry: CalendarEntry; occurrence: number; start: number; end: number; column: number; columns: number }

export function calendarWallMinute(value: bigint | number, timezone: string) {
  const time = calendarInstant(value, timezone)
  return time.hour * 60 + time.minute + time.second / 60
}

export function calendarTimedTiles(day: CalendarDate, entries: CalendarEntry[], timezone: string) {
  const windows = calendarDayWindows([day], timezone).get(day.toString()) ?? []
  const intervals = entries.flatMap(entry => {
    const timing = entry.data?.timing?.value
    if (timing?.case === 'timedEvent') {
      const { startAt, endAt } = timing.value
      if (startAt === undefined || endAt === undefined) return []
      return calendarClippedIntervals(Number(startAt), Number(endAt), windows).map(interval => {
        const start = calendarWallMinute(interval.from, timezone)
        const last = calendarInstant(interval.until, timezone)
        const end = last.toPlainDate().equals(day) ? calendarWallMinute(interval.until, timezone) : 1440
        const duration = (interval.until - interval.from) / minuteMs
        return { entry, occurrence: interval.from, start, end: Math.min(1440, end <= start ? start + duration : end) }
      })
    }
    if (timing?.case === 'dueAt') {
      const when = calendarInstant(timing.value, timezone)
      if (!when.toPlainDate().equals(day)) return []
      const start = when.hour * 60 + when.minute
      return [{ entry, occurrence: Number(timing.value), start, end: Math.min(1440, start + 30) }]
    }
    return []
  }).map(interval => {
    const start = Math.min(1410, interval.start)
    return { ...interval, start, end: Math.max(interval.end, start + 30) }
  }).sort((a, b) => a.start - b.start || b.end - a.end)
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
