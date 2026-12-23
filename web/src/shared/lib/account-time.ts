import { locale, t } from '../i18n'
import { Temporal } from '@js-temporal/polyfill'
import { DisplayError } from '../errors/errors'

type Timestamp = bigint | number | Date

const defaultTimeFormat: Intl.DateTimeFormatOptions = {
  year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric',
}
export const shortDateTime: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'short' }
export const clockTime: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit' }

export function relativeAccountTime(timestamp: number) {
  const relativeTime = new Intl.RelativeTimeFormat(locale(), { numeric: 'auto' })
  const minutes = Math.max(0, Math.floor((Date.now() - timestamp) / 60_000))
  if (minutes < 1) return t('shared.now')
  if (minutes < 60) return relativeTime.format(-minutes, 'minute')
  if (minutes < 1440) return relativeTime.format(-Math.floor(minutes / 60), 'hour')
  if (minutes < 10080) return relativeTime.format(-Math.floor(minutes / 1440), 'day')
  if (minutes < 43200) return relativeTime.format(-Math.floor(minutes / 10080), 'week')
  if (minutes < 525600) return relativeTime.format(-Math.floor(minutes / 43200), 'month')
  return relativeTime.format(-Math.floor(minutes / 525600), 'year')
}

export function formatAccountTime(value: Timestamp, timezone: string, options = defaultTimeFormat) {
  return value ? new Intl.DateTimeFormat(locale(), { ...options, timeZone: timezone }).format(Number(value)) : '—'
}

export function accountInstant(value: Timestamp, timezone: string) {
  return Temporal.Instant.fromEpochMilliseconds(Number(value)).toZonedDateTimeISO(timezone)
}

export function formatAccountDateTime(value: Timestamp, timezone: string): string {
  return formatAccountTime(value, timezone, { dateStyle: 'medium', timeStyle: 'medium' })
}

export function accountDate(value: Timestamp, timezone: string) {
  return accountInstant(value, timezone).toPlainDate()
}

export function accountLocalInput(value: Timestamp, timezone: string) {
  return accountInstant(value, timezone).toPlainDateTime().toString({ smallestUnit: 'minute' })
}

export function parseAccountLocalTime(value: string, timezone: string, original?: bigint) {
  if (original !== undefined && accountLocalInput(original, timezone) === value) return original
  const input = Temporal.PlainDateTime.from(value)
  const instant = input.toZonedDateTime(timezone, { disambiguation: 'earlier' })
  if (!input.equals(instant.toPlainDateTime())) throw new DisplayError(() => t('shared.dst'))
  return BigInt(instant.epochMilliseconds)
}
