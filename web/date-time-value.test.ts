import { describe, expect, test } from 'bun:test'
import { dateTimeInputText, dateTimeInputValue } from './src/date-time-value'

describe('date and time picker values', () => {
  test('uses the same date, time, and local datetime wire formats', () => {
    expect(dateTimeInputValue('2028-02-29', 'date')).toBe('2028-02-29')
    expect(dateTimeInputValue('23:59', 'time')).toBe('23:59')
    expect(dateTimeInputValue('2028-02-29 ０６：３１', 'date-time')).toBe('2028-02-29T06:31')
    expect(dateTimeInputText('2028-02-29T06:31')).toBe('2028-02-29 06:31')
  })

  test('distinguishes clearing a field from partial and invalid values', () => {
    expect(dateTimeInputValue('', 'date-time')).toBe('')
    expect(dateTimeInputValue('2028-02-', 'date')).toBeUndefined()
    expect(dateTimeInputValue('0000-01-01', 'date')).toBeUndefined()
    expect(dateTimeInputValue('2026-02-29', 'date')).toBeUndefined()
    expect(dateTimeInputValue('24:00', 'time')).toBeUndefined()
    expect(dateTimeInputValue('2028-02-29 06:60', 'date-time')).toBeUndefined()
  })
})
