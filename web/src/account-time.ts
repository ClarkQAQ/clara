import { Temporal } from '@js-temporal/polyfill'
import { DisplayError } from './errors'

type Timestamp = bigint | number | Date

const defaultTimeFormat: Intl.DateTimeFormatOptions = {
  year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric',
}
export const shortDateTime: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'short' }
export const clockTime: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit' }

export function formatAccountTime(value: Timestamp, timezone: string, options = defaultTimeFormat) {
  return value ? new Intl.DateTimeFormat('zh-CN', { ...options, timeZone: timezone }).format(Number(value)) : '—'
}

export function accountInstant(value: Timestamp, timezone: string) {
  return Temporal.Instant.fromEpochMilliseconds(Number(value)).toZonedDateTimeISO(timezone)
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
  if (!input.equals(instant.toPlainDateTime())) throw new DisplayError('所选时刻因夏令时切换而不存在，请选择其他时间。')
  return BigInt(instant.epochMilliseconds)
}
