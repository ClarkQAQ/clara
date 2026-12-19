import { Temporal } from '@js-temporal/polyfill'

export type CalendarDate = Temporal.PlainDate

export const calendarWeekdays = ['一', '二', '三', '四', '五', '六', '日']

export function calendarToday(timezone: string) {
  return Temporal.Now.plainDateISO(timezone).toString()
}

export function calendarDate(value: string) {
  return Temporal.PlainDate.from(value)
}

export function firstOfWeek(date: CalendarDate) {
  return date.subtract({ days: date.dayOfWeek - 1 })
}

export function calendarMonthRange(date: CalendarDate) {
  const from = firstOfWeek(date.with({ day: 1 }))
  const last = date.with({ day: date.daysInMonth })
  return { from, until: last.add({ days: 8 - last.dayOfWeek }) }
}

export function calendarDays(from: CalendarDate, count: number) {
  return Array.from({ length: count }, (_, index) => from.add({ days: index }))
}

export function calendarMonthWeeks(date: CalendarDate) {
  const { from, until } = calendarMonthRange(date)
  return Array.from({ length: from.until(until).days / 7 }, (_, index) => calendarDays(from.add({ weeks: index }), 7))
}

export function calendarDateLabel(date: CalendarDate, includeYear = false) {
  return (includeYear ? date.year + '年' : '') + date.month + '月' + date.day + '日'
}
