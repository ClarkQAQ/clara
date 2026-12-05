import { describe, expect, test } from 'bun:test'
import { accountDate, accountLocalInput, clockTime, formatAccountTime, parseAccountLocalTime } from './src/account-time'

describe('account time', () => {
  test('uses the account zone for clock labels and date grouping at midnight', () => {
    const before = Date.parse('2026-12-04T15:59:00Z')
    const after = Date.parse('2026-12-04T16:01:00Z')
    const zone = 'Asia/Shanghai'
    const today = accountDate(after, zone)

    expect(today.toString()).toBe('2026-12-05')
    expect(today.subtract({ days: 1 }).equals(accountDate(before, zone))).toBe(true)
    expect(accountDate(before, 'America/Los_Angeles').equals(accountDate(after, 'America/Los_Angeles'))).toBe(true)
    expect(formatAccountTime(after, zone, { ...clockTime, hourCycle: 'h23' })).toBe('00:01')
    expect(formatAccountTime(after, 'America/Los_Angeles', clockTime)).toBe('08:01')
  })

  test('round-trips absolute filter boundaries when switching the account zone', () => {
    const timestamp = BigInt(Date.parse('2026-12-04T16:01:00Z'))
    for (const zone of ['Asia/Shanghai', 'America/Los_Angeles']) {
      expect(parseAccountLocalTime(accountLocalInput(timestamp, zone), zone)).toBe(timestamp)
    }
  })
})
