import { locale, t } from '../../../web/src/shared/i18n'
import { useLayoutEffect, useMemo, useRef, type KeyboardEvent } from 'react'
import type { CalendarEntry } from '../../../web/src/rpc/cloud/v1/calendar_pb'
import { calendarDateLabel, calendarDays, calendarMonthLabel, calendarMonthWeeks, calendarWeekdays, type CalendarDate } from '../../../web/src/shared/lib/calendar-date'
import { calendarAllDay, calendarEntriesByDay, calendarEntryTime, calendarHours, calendarMonthTiles, calendarRange, calendarTimedTiles, calendarWallMinute, type CalendarTile, type CalendarView } from './calendar-date'
import './calendar.css'

type DateSelection = {
  date: CalendarDate
  today: string
  select: (date: CalendarDate) => void
}

export type CalendarEntries = { entries: CalendarEntry[]; timezone: string; open: (entry: CalendarEntry, trigger: HTMLButtonElement) => void }
type LunarLabel = (date: CalendarDate) => string

function navigateDate(event: KeyboardEvent<HTMLButtonElement>, date: CalendarDate, select: DateSelection['select']) {
  const days = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[event.key]
  if (days === undefined) return
  event.preventDefault()
  const next = date.add({ days })
  const grid = event.currentTarget.closest('[data-calendar-grid]')
  select(next)
  requestAnimationFrame(() => grid?.querySelector<HTMLButtonElement>(`[data-calendar-date="${next}"]`)?.focus())
}

function CalendarWeekdays({ narrow }: { narrow?: boolean }) {
  return <span className="calendar-weekdays" aria-hidden="true">
    {calendarWeekdays().map(label => <span key={label}>{narrow ? label[0] : label}</span>)}
  </span>
}

function CalendarPill({ entry, timezone, open, tile }: Omit<CalendarEntries, 'entries'> & { entry: CalendarEntry; tile: CalendarTile }) {
  const timed = !calendarAllDay(entry)
  const time = timed ? calendarEntryTime(entry, timezone)?.split(' ').at(-1) : undefined
  return <button type="button" className="calendar-pill" style={{ gridColumn: tile.day + 1, gridRow: tile.row + 1 }}
    onClick={event => open(entry, event.currentTarget)}>
    <span>{entry.data?.title}</span>{time && <time>{time}</time>}
  </button>
}

export function CalendarMonth({ date, today, select, entries, timezone, open, lunar }: DateSelection & CalendarEntries & { lunar?: LunarLabel }) {
  const month = calendarMonthWeeks(date)
  const byDay = useMemo(() => calendarEntriesByDay(entries, month.flat(), timezone), [entries, date.toString(), timezone])
  const key = date.toString()
  return <div className="calendar-month" data-lunar={!!lunar || undefined} data-calendar-grid aria-label={t('calendar.monthGrid')}>
    <CalendarWeekdays />
    <div className="calendar-month-weeks">
      {month.map(week => {
        const { tiles, overflow } = calendarMonthTiles(week, byDay, 3)
        return <div className="calendar-month-week" key={week[0].toString()}>
          {week.map((day, index) => {
            const dayKey = day.toString()
            const items = byDay.get(dayKey) ?? []
            const lunarLabel = lunar?.(day)
            const label = [calendarDateLabel(day, true), lunarLabel, items.length ? t('common.itemCount', { count: items.length }) : ''].filter(Boolean).join(locale() === 'en' ? ', ' : '，')
            return <div key={dayKey} className="calendar-month-cell" data-outside={day.month !== date.month || undefined}>
              <button type="button" className="calendar-day-button" data-calendar-date={dayKey} aria-label={label}
                aria-current={dayKey === today ? 'date' : undefined} aria-pressed={dayKey === key} tabIndex={dayKey === key ? 0 : -1}
                onKeyDown={event => navigateDate(event, day, select)} onClick={() => select(day)}>
                <span className="calendar-date-number">{day.day}</span>
                {lunar && <span className="calendar-lunar">{lunarLabel}</span>}
                <span className="calendar-cell-marks" aria-hidden="true">
                  {items.slice(0, 3).map(entry => <i key={entry.id} />)}
                </span>
              </button>
              {overflow[index] > 0 && <button className="calendar-day-overflow" type="button" onClick={() => select(day)}
                aria-label={t('calendar.more', { date: calendarDateLabel(day), count: overflow[index] })}>+{overflow[index]}</button>}
            </div>
          })}
          <div className="calendar-month-entries">
            {tiles.map(tile => <CalendarPill key={tile.entry.id} entry={tile.entry} tile={tile} timezone={timezone} open={open} />)}
          </div>
        </div>
      })}
    </div>
  </div>
}

export function CalendarYear({ date, today, select, entries, timezone }: DateSelection & Pick<CalendarEntries, 'entries' | 'timezone'>) {
  const byDay = useMemo(() => {
    const { from, until } = calendarRange(date, 'year')
    return calendarEntriesByDay(entries, calendarDays(from, from.until(until).days), timezone)
  }, [date.year, entries, timezone])
  return <div className="calendar-year" aria-label={t('calendar.yearGrid')}>
    {Array.from({ length: 12 }, (_, index) => {
      const month = date.with({ month: index + 1, day: 1 })
      return <button className="calendar-year-month" type="button" key={month.toString()}
        aria-label={calendarMonthLabel(month, true)} onClick={() => select(date.with({ month: index + 1 }))}>
        <span className="calendar-year-month-title">{calendarMonthLabel(month)}</span>
        <CalendarWeekdays narrow />
        <span className="calendar-mini-days" aria-hidden="true">
          {calendarMonthWeeks(month).flat().map(day => {
            const key = day.toString()
            return <span key={key} data-today={key === today || undefined}
              data-marked={!!byDay.get(key)?.length || undefined}>{day.month === month.month ? day.day : ''}</span>
          })}
        </span>
      </button>
    })}
  </div>
}

export function CalendarTimeline({ view, date, today, select, entries, timezone, open, now, lunar }: DateSelection & CalendarEntries & {
  view: Extract<CalendarView, 'day' | 'week'>
  now: number
  lunar?: LunarLabel
}) {
  const range = calendarRange(date, view)
  const days = calendarDays(range.from, view === 'week' ? 7 : 1)
  const byDay = useMemo(() => calendarEntriesByDay(entries, days, timezone), [entries, range.from.toString(), view, timezone])
  const allDay = calendarMonthTiles(days, new Map([...byDay].map(([day, items]) => [day, items.filter(calendarAllDay)])), 3)
  const scroller = useRef<HTMLDivElement>(null)
  const timeline = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const height = timeline.current?.offsetHeight
    if (height && scroller.current) scroller.current.scrollTop = height * 7 / 24
  }, [range.from.toString(), view])

  return <div className="calendar-timeline" data-view={view} ref={scroller} aria-label={view === 'day' ? t('calendar.daySchedule') : t('calendar.weekSchedule')}>
    <div className="calendar-timeline-inner">
      <div className="calendar-timeline-top">
        <div className="calendar-timeline-head" data-calendar-grid>
          <span aria-hidden="true" />
          {days.map(day => {
            const key = day.toString()
            return <button type="button" key={key} data-calendar-date={key}
              aria-current={key === today ? 'date' : undefined} aria-pressed={key === date.toString()}
              aria-label={day.toLocaleString(locale(), { dateStyle: 'full' })}
              tabIndex={key === date.toString() ? 0 : -1}
              onKeyDown={event => navigateDate(event, day, select)} onClick={() => select(day)}>
              <span>{day.toLocaleString(locale(), { weekday: 'short' })}</span>
              <span className="calendar-date-number">{day.day}</span>
              {lunar && <span className="calendar-lunar">{lunar(day)}</span>}
            </button>
          })}
        </div>
        {allDay.tiles.length > 0 && <div className="calendar-timeline-all-day">
          <span>{t('calendar.allDay')}</span>
          <div className="calendar-timeline-all-day-grid">
            {allDay.tiles.map(tile => <CalendarPill key={tile.entry.id} entry={tile.entry} tile={tile} timezone={timezone} open={open} />)}
            {allDay.overflow.some(Boolean) && <div className="calendar-timeline-overflow">
              {allDay.overflow.map((count, index) => count > 0
                ? <button key={index} type="button" aria-label={t('calendar.more', { date: calendarDateLabel(days[index]), count })}
                  onClick={() => select(days[index])}>+{count}</button>
                : <span key={index} />)}
            </div>}
          </div>
        </div>}
      </div>
      <div className="calendar-timeline-grid" ref={timeline}>
        <div className="calendar-hours" aria-hidden="true">
          {calendarHours.map(hour => <span key={hour}>{String(hour).padStart(2, '0')}:00</span>)}
        </div>
        {days.map(day => {
          const key = day.toString()
          return <div key={key} className="calendar-hour-column">
            {calendarTimedTiles(day, byDay.get(key) ?? [], timezone).map(tile => (
              <button key={tile.entry.id} className="calendar-time-tile" type="button"
                style={{ top: Math.min(99, tile.start / 14.4) + '%', height: (tile.end - tile.start) / 14.4 + '%',
                  left: (tile.column * 100 / tile.columns) + '%', width: (100 / tile.columns) + '%' }}
                onClick={event => open(tile.entry, event.currentTarget)}>
                <strong>{tile.entry.data?.title}</strong><time>{calendarEntryTime(tile.entry, timezone, day)}</time>
              </button>
            ))}
            {key === today && <span className="calendar-now-line" style={{ top: calendarWallMinute(now, timezone) / 14.4 + '%' }} />}
          </div>
        })}
      </div>
    </div>
  </div>
}
