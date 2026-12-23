import { locale, t } from '../i18n'
import { Temporal } from '@js-temporal/polyfill'

export type CalendarDate = Temporal.PlainDate

export function calendarWeekdays() {
  return [
    t('calendar.weekday.mon'), t('calendar.weekday.tue'), t('calendar.weekday.wed'),
    t('calendar.weekday.thu'), t('calendar.weekday.fri'), t('calendar.weekday.sat'), t('calendar.weekday.sun'),
  ]
}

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
  const { year, day } = date
  const month = locale() === 'en' ? date.toLocaleString('en', { month: 'short' }) : date.month
  return includeYear ? t('calendar.fullDate', { year, month, day }) : t('calendar.shortDate', { month, day })
}

export function calendarMonthLabel(date: CalendarDate, includeYear = false) {
  const month = locale() === 'en' ? date.toLocaleString('en', { month: 'long' }) : date.month
  return includeYear ? t('calendar.yearMonth', { year: date.year, month }) : t('calendar.month', { month })
}
