import { expect, test } from 'bun:test'
import { filterDropdownOptions } from './src/dropdown'
import { browserTimezone, defaultAccountTimezone, supportsAccountTimezone, timezoneOptions } from './src/timezone-options'

const winter = new Date('2026-01-15T00:00:00Z')

test('initializes registration from the browser time zone', () => {
  expect(browserTimezone()).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone || defaultAccountTimezone)
})

test('lists UTC and preserves the account time zone across browser lists', () => {
  const options = timezoneOptions('US/Eastern', winter)
  expect(options).toContainEqual({ value: 'UTC', label: 'UTC (UTC+00:00)' })
  expect(options).toContainEqual({ value: 'US/Eastern', label: 'US/Eastern (UTC-05:00)' })
  expect(new Set(options.map(option => option.value)).size).toBe(options.length)
  expect(supportsAccountTimezone('US/Eastern')).toBe(true)
  expect(supportsAccountTimezone('Invalid/Zone')).toBe(false)
})

test('searches case-insensitively by time zone, city name, and UTC offset', () => {
  const options = timezoneOptions('America/New_York', winter)
  const newYork = { value: 'America/New_York', label: 'America/New_York (UTC-05:00)' }
  expect(filterDropdownOptions(options, ' new york ')).toContainEqual(newYork)
  expect(filterDropdownOptions(options, 'ＡＭＥＲＩＣＡ/New_York')).toContainEqual(newYork)
  expect(filterDropdownOptions(options, 'UTC-05:00')).toContainEqual(newYork)
  expect(filterDropdownOptions(options, '+08:00')).toContainEqual({ value: 'Asia/Shanghai', label: 'Asia/Shanghai (UTC+08:00)' })
  expect(filterDropdownOptions(options, 'Invalid/Zone')).toEqual([])
})

test('shows the UTC offset for the supplied instant across daylight saving time', () => {
  const summer = new Date('2026-07-15T00:00:00Z')
  const newYork = timezoneOptions('America/New_York', summer).find(option => option.value === 'America/New_York')
  expect(newYork?.label).toBe('America/New_York (UTC-04:00)')
})
