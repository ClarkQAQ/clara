import { describe, expect, test } from 'bun:test'
import { create, type MessageInitShape } from '@bufbuild/protobuf'
import {
  calendarDate, calendarDays, calendarEntriesByDay, calendarLocalInput, calendarMonthTiles, calendarMonthWeeks,
  calendarParseLocal, calendarRange, calendarReminderDateOptions, calendarShift, calendarTimedTiles,
} from './src/calendar-date'
import { CalendarEntryKind, CalendarEntrySchema, CalendarTimingSchema } from './src/rpc/cloud/v1/calendar_pb'

function entry(id: string, value: MessageInitShape<typeof CalendarTimingSchema>['value'], kind = CalendarEntryKind.TASK) {
  return create(CalendarEntrySchema, { id, data: { title: id, kind, timing: { value } } })
}

function instant(iso: string) {
  return BigInt(Date.parse(iso))
}

describe('calendar civil dates', () => {
  test('places reminder shortcuts in the next Monday-first week', () => {
    const dates = (today: string) => calendarReminderDateOptions(calendarDate(today)).map(item => item.date.toString())
    expect(dates('2026-12-11')).toEqual(['2026-12-11', '2026-12-12', '2026-12-19', '2026-12-14'])
    expect(dates('2026-12-27')).toEqual(['2026-12-27', '2026-12-28', '2027-01-02', '2026-12-28'])
  })

  test('shows complete Monday-first weeks and handles leap dates', () => {
    const date = calendarDate('2028-02-29')
    const month = calendarMonthWeeks(date)
    expect(month).toHaveLength(5)
    expect(month[0][0].toString()).toBe('2028-01-31')
    expect(month.at(-1)?.at(-1)?.toString()).toBe('2028-03-05')
    expect(calendarShift(date, 'year', 1).toString()).toBe('2029-02-28')
    expect(calendarRange(calendarDate('2026-01-01'), 'week').from.toString()).toBe('2025-12-29')
  })

  test('rejects a skipped wall-clock time and preserves the existing repeated instant', () => {
    const zone = 'America/New_York'
    expect(() => calendarParseLocal('2026-03-08T02:30', zone)).toThrow('\u590F\u4EE4\u65F6')
    const first = instant('2026-11-01T05:30:00Z')
    const second = instant('2026-11-01T06:30:17Z')
    expect(calendarLocalInput(second, zone)).toBe('2026-11-01T01:30')
    expect(calendarParseLocal('2026-11-01T01:30', zone, second)).toBe(second)
    expect(calendarParseLocal('2026-11-01T01:30', zone)).toBe(first)
  })
})

describe('reminder calendar layout', () => {
  test('maps civil dates unchanged, timed deadlines by account zone, and omits undated items', () => {
    const days = calendarDays(calendarDate('2026-11-24'), 2)
    const entries = [
      entry('whole day', {case:'dueDate', value:'2026-11-24'}),
      entry('deadline', {case:'dueAt', value:instant('2026-11-24T20:00:00Z')}),
      entry('later', undefined),
    ]
    const local = calendarEntriesByDay(entries,days,'Asia/Shanghai')
    expect(local.get('2026-11-24')).toEqual([entries[0]])
    expect(local.get('2026-11-25')).toEqual([entries[1]])
    const utc = calendarEntriesByDay(entries,days,'UTC')
    expect(utc.get('2026-11-24')).toEqual(entries.slice(0,2))
    const month = calendarMonthTiles(days,utc,1)
    expect(month.tiles[0].entry).toBe(entries[0])
    expect(month.overflow).toEqual([1,0])
  })

  test('allows simultaneous reminders at repeated wall-clock times', () => {
    const day = calendarDate('2026-11-01')
    const entries = ['2026-11-01T05:30:00Z','2026-11-01T06:30:00Z','2026-11-01T08:30:00Z']
      .map(value=>entry(value,{case:'dueAt',value:instant(value)}))
    const tiles = calendarTimedTiles(day,entries,'America/New_York')
    expect(tiles.map(tile=>[tile.start,tile.column,tile.columns])).toEqual([[90,0,2],[90,1,2],[210,0,1]])
  })
})
