import { Temporal } from '@js-temporal/polyfill'

export type DateTimeMode = 'date' | 'time' | 'date-time'

export function dateTimeInputValue(raw: string, mode: DateTimeMode) {
  const text = raw.normalize('NFKC').trim()
  if (!text) return ''
  try {
    if (mode === 'date' && /^\d{4}-\d{2}-\d{2}$/.test(text)) {
      const date = Temporal.PlainDate.from(text)
      if (date.year > 0) return date.toString()
    }
    if (mode === 'time' && /^\d{2}:\d{2}$/.test(text)) return Temporal.PlainTime.from(text).toString({ smallestUnit: 'minute' })
    if (mode === 'date-time' && /^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}$/.test(text)) {
      const dateTime = Temporal.PlainDateTime.from(text)
      if (dateTime.year > 0) return dateTime.toString({ smallestUnit: 'minute' })
    }
  } catch (error) {
    if (!(error instanceof RangeError)) throw error
  }
  return undefined
}

export function dateTimeInputText(value: string) {
  return value.replace('T', ' ')
}
