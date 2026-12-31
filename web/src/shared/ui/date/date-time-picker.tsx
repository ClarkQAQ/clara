import { t, useLocale } from '../../i18n'
import { useId, useImperativeHandle, useLayoutEffect, useRef, useState, type KeyboardEvent, type Ref, type RefObject } from 'react'
import { CalendarDays, ChevronLeft, ChevronRight, Clock } from 'lucide-react'
import { accountLocalInput } from '../../lib/account-time'
import { calendarDate, calendarDateLabel, calendarMonthLabel, calendarMonthWeeks, calendarWeekdays, type CalendarDate } from '../../lib/calendar-date'
import { dateTimeInputText, dateTimeInputValue, type DateTimeMode } from '../../lib/date-time-value'
import { FloatingOptions } from '../dropdown'
import { TooltipButton } from '../tooltip'
import './date-time-picker.css'

const fieldFormats = { date: 'YYYY-MM-DD', time: 'HH:mm', 'date-time': 'YYYY-MM-DD HH:mm' }
const fieldKinds = { get date() { return t('shared.date') }, get time() { return t('shared.time') }, get 'date-time'() { return t('shared.dateTime') } }
const firstDate = calendarDate('0001-01-01')
const lastDate = calendarDate('9999-12-31')

type DateTimePickerProps = {
  mode: DateTimeMode
  label: string
  timezone: string
  name?: string
  value?: string
  defaultValue?: string
  onChange?: (value: string) => void
  required?: boolean
  disabled?: boolean
  ref?: Ref<HTMLInputElement>
}

function pickerField(value: string) {
  return { value, text: dateTimeInputText(value) }
}

function currentHint(mode: DateTimeMode, timezone: string, now = Date.now()) {
  const local = accountLocalInput(now, timezone)
  if (mode === 'date-time') return dateTimeInputText(local)
  const [date, time] = local.split('T')
  return mode === 'date' ? date : time
}

function useCurrentHint(mode: DateTimeMode, timezone: string, enabled: boolean) {
  const [hint, setHint] = useState('')
  useLayoutEffect(() => {
    if (!enabled) return
    let timer: number
    function refresh() {
      window.clearTimeout(timer)
      const now = Date.now()
      setHint(currentHint(mode, timezone, now))
      if (!document.hidden) timer = window.setTimeout(refresh, 60_000 - now % 60_000)
    }
    refresh()
    document.addEventListener('visibilitychange', refresh)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [enabled, mode, timezone])
  return enabled ? hint : ''
}

export function DateTimePicker({ mode, label, timezone, name, value, defaultValue = '', onChange, required, disabled, ref }: DateTimePickerProps) {
  const language = useLocale()
  const id = useId()
  const root = useRef<HTMLDivElement>(null)
  const anchor = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const openingControl = useRef<HTMLElement>(null)
  const initialFocus = useRef<HTMLButtonElement>(null)
  const [field, setField] = useState(() => pickerField(value ?? defaultValue))
  const [hintDismissed, setHintDismissed] = useState(false)
  const [selection, setSelection] = useState<{ day: string; time: string; today: string }>()
  const normalized = dateTimeInputValue(field.text, mode)
  const invalid = normalized === undefined || !!required && normalized === '' && field.text !== ''
  const open = !!selection && !disabled
  const hint = useCurrentHint(mode, timezone, !field.text && !hintDismissed)
  const canAccept = !!hint && !open && !disabled

  if (value !== undefined && value !== field.value) setField(pickerField(value))
  useImperativeHandle(ref, () => input.current!, [])

  useLayoutEffect(() => {
    input.current?.setCustomValidity(invalid ? t('shared.invalidDate', { field: fieldKinds[mode], format: fieldFormats[mode] }) : '')
  }, [invalid, mode, language])

  useLayoutEffect(() => {
    if (open) initialFocus.current?.focus({ preventScroll: true })
  }, [open])

  useLayoutEffect(() => {
    if (disabled) setSelection(undefined)
  }, [disabled])

  useLayoutEffect(() => {
    const form = input.current?.form
    function reset() {
      setField(pickerField(value ?? defaultValue))
      setHintDismissed(false)
      setSelection(undefined)
    }
    form?.addEventListener('reset', reset)
    return () => form?.removeEventListener('reset', reset)
  }, [defaultValue, value])

  function edit(text: string) {
    const parsed = dateTimeInputValue(text, mode)
    setHintDismissed(false)
    setField({ text, value: parsed ?? field.value })
    if (parsed !== undefined && parsed !== field.value) onChange?.(parsed)
  }

  function acceptHint() {
    edit(currentHint(mode, timezone))
  }

  function inputKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    if (open || event.defaultPrevented || event.nativeEvent.isComposing || event.keyCode === 229) return
    if (event.altKey && event.key === 'ArrowDown') {
      event.preventDefault()
      show(event.currentTarget)
      return
    }
    if (!canAccept || event.shiftKey || event.altKey || event.ctrlKey || event.metaKey) return
    if (event.key === 'Tab') {
      event.preventDefault()
      acceptHint()
    } else if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      setHintDismissed(true)
    }
  }

  function show(control: HTMLElement) {
    openingControl.current = control
    const [today, now] = accountLocalInput(Date.now(), timezone).split('T')
    const [day, time] = mode === 'time' ? ['', field.value] : field.value.split('T')
    setSelection({ day: day || today, time: time || now, today })
  }

  function dismiss(restoreFocus = false) {
    if (restoreFocus) openingControl.current?.focus({ preventScroll: true })
    setSelection(undefined)
  }

  function commit(next: string) {
    edit(dateTimeInputText(next))
    dismiss(true)
  }

  return <div className="date-time-field" data-mode={mode} ref={root} tabIndex={-1} onBlur={event => {
    if (open && event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)) dismiss()
  }} onKeyDown={event => {
    if (!open || event.nativeEvent.isComposing || event.keyCode === 229) return
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      dismiss(true)
    }
    if (event.key === 'Enter' && event.target === input.current) {
      event.preventDefault()
      if (input.current?.reportValidity()) dismiss(true)
    }
  }}>
    <label htmlFor={id}>{label}</label>
    <div className="date-time-input" ref={anchor}>
      <input type="text" id={id} ref={input} value={field.text} className="date-time-text"
        placeholder={hint} aria-keyshortcuts={canAccept ? 'Tab' : undefined}
        autoComplete="off" spellCheck={false} required={required} disabled={disabled}
        aria-invalid={invalid || undefined} onKeyDown={inputKeyDown} onChange={event => edit(event.target.value)} onBlur={() => {
          setHintDismissed(false)
          if (normalized !== undefined && field.text !== dateTimeInputText(normalized)) setField(pickerField(normalized))
        }} />
      {canAccept && <button type="button" className="date-time-accept" tabIndex={-1}
        aria-label={t('shared.select', { label: hint })} onMouseDown={event => event.preventDefault()}
        onClick={acceptHint}>Tab</button>}
      <TooltipButton label={t('shared.select', { label })} className="icon date-time-trigger" disabled={disabled}
        aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? id + '-picker' : undefined}
        onClick={event => open ? dismiss() : show(event.currentTarget)}>
        {mode === 'time' ? <Clock aria-hidden="true" /> : <CalendarDays aria-hidden="true" />}
      </TooltipButton>
    </div>
    {name && <input type="hidden" name={name} value={field.value} disabled={disabled} />}
    {open && <FloatingOptions anchor={anchor} root={root} close={() => dismiss()} id={id + '-picker'}
      label={t('shared.select', { label })} minWidth={mode === 'time' ? 192 : 288} className="date-time-popover" role="dialog" fitContent>
      <div className="date-time-content">
        {mode !== 'time' && <DateChoices selected={selection.day} today={selection.today}
          initialFocus={initialFocus} change={day => mode === 'date' ? commit(day) : setSelection({ ...selection, day })} />}
        {mode !== 'date' && <TimeChoices time={selection.time} initialFocus={mode === 'time' ? initialFocus : undefined}
          change={time => setSelection({ ...selection, time })} />}
        {((!required && !!field.text) || mode !== 'date') && <div className="date-time-actions">
          {!required && !!field.text && <button type="button" className="chip" onClick={() => commit('')}>{t('shared.clear')}</button>}
          {mode !== 'date' && <button type="button" className="primary"
            onClick={() => commit(mode === 'time' ? selection.time : `${selection.day}T${selection.time}`)}>{t('shared.ok')}</button>}
        </div>}
      </div>
    </FloatingOptions>}
  </div>
}

function DateChoices({ selected, today, initialFocus, change }: {
  selected: string; today: string; initialFocus: RefObject<HTMLButtonElement | null>; change: (date: string) => void
}) {
  const monthLabel = useId()
  const [day, setDay] = useState(() => calendarDate(selected || today))
  const month = day.with({ day: 1 })
  const focusDay = useRef(false)

  useLayoutEffect(() => {
    if (!focusDay.current) return
    focusDay.current = false
    initialFocus.current?.focus()
  }, [day, initialFocus])

  function move(nextDay: CalendarDate, fromGrid: boolean) {
    const next = nextDay.year < firstDate.year ? firstDate : nextDay.year > lastDate.year ? lastDate : nextDay
    focusDay.current = fromGrid
    setDay(next)
  }

  function key(event: KeyboardEvent<HTMLButtonElement>, from: CalendarDate) {
    let next: CalendarDate
    switch (event.key) {
      case 'ArrowLeft': next = from.subtract({ days: 1 }); break
      case 'ArrowRight': next = from.add({ days: 1 }); break
      case 'ArrowUp': next = from.subtract({ days: 7 }); break
      case 'ArrowDown': next = from.add({ days: 7 }); break
      case 'Home': next = from.subtract({ days: from.dayOfWeek - 1 }); break
      case 'End': next = from.add({ days: 7 - from.dayOfWeek }); break
      case 'PageUp': next = event.shiftKey ? from.subtract({ years: 1 }) : from.subtract({ months: 1 }); break
      case 'PageDown': next = event.shiftKey ? from.add({ years: 1 }) : from.add({ months: 1 }); break
      default: return
    }
    event.preventDefault()
    move(next, true)
  }

  return <div className="date-time-calendar">
    <div className="date-time-month">
      <strong id={monthLabel} aria-live="polite">{calendarMonthLabel(month, true)}</strong>
      <TooltipButton className="icon" label={t('shared.previousMonth')} disabled={month.equals(firstDate)}
        onClick={() => move(day.subtract({ months: 1 }), false)}><ChevronLeft aria-hidden="true" /></TooltipButton>
      <TooltipButton className="icon" label={t('shared.nextMonth')} disabled={month.equals(lastDate.with({ day: 1 }))}
        onClick={() => move(day.add({ months: 1 }), false)}><ChevronRight aria-hidden="true" /></TooltipButton>
    </div>
    <div role="grid" aria-labelledby={monthLabel} className="date-time-days">
      <div role="row">
        {calendarWeekdays().map(weekday => <span key={weekday} role="columnheader" aria-label={t('shared.weekday', { day: weekday })}>{weekday}</span>)}
      </div>
      {calendarMonthWeeks(month).map(week => <div role="row" key={week[0].toString()}>
        {week.map(date => {
          const iso = date.toString()
          const active = date.equals(day)
          return <div role="gridcell" aria-selected={iso === selected} key={iso}>
            <button type="button" aria-label={calendarDateLabel(date, true)} aria-current={iso === today ? 'date' : undefined}
              data-outside-month={date.month !== month.month || undefined} disabled={date.year < firstDate.year || date.year > lastDate.year}
              tabIndex={active ? 0 : -1} ref={active ? initialFocus : undefined} onKeyDown={event => key(event, date)}
              onClick={() => { move(date, true); change(iso) }}>{date.day}</button>
          </div>
        })}
      </div>)}
    </div>
  </div>
}

function TimeChoices({ time, initialFocus, change }: {
  time: string; initialFocus?: RefObject<HTMLButtonElement | null>; change: (time: string) => void
}) {
  const [hour, minute] = time.split(':').map(Number)
  return <div className="date-time-clock">
    <ClockList label={t('shared.hour')} count={24} selected={hour} initialFocus={initialFocus}
      change={hours => change(`${clockNumber(hours)}:${clockNumber(minute)}`)} />
    <ClockList label={t('shared.minute')} count={60} selected={minute}
      change={minutes => change(`${clockNumber(hour)}:${clockNumber(minutes)}`)} />
  </div>
}

function clockNumber(value: number) {
  return String(value).padStart(2, '0')
}

function ClockList({ label, count, selected, change, initialFocus }: {
  label: string; count: number; selected: number; change: (value: number) => void; initialFocus?: RefObject<HTMLButtonElement | null>
}) {
  const id = useId()
  const list = useRef<HTMLDivElement>(null)
  const moveFocus = useRef(false)

  useLayoutEffect(() => {
    const panel = list.current
    const active = panel?.querySelector<HTMLButtonElement>('[aria-selected="true"]')
    if (!active || !panel) return
    if (moveFocus.current) active.focus({ preventScroll: true })
    moveFocus.current = false
    const frame = requestAnimationFrame(() => {
      const panelRect = panel.getBoundingClientRect()
      const rect = active.getBoundingClientRect()
      if (rect.top < panelRect.top) panel.scrollTop += rect.top - panelRect.top
      if (rect.bottom > panelRect.bottom) panel.scrollTop += rect.bottom - panelRect.bottom
    })
    return () => cancelAnimationFrame(frame)
  }, [selected])

  function key(event: KeyboardEvent<HTMLButtonElement>) {
    let next: number
    switch (event.key) {
      case 'ArrowUp': next = Math.max(0, selected - 1); break
      case 'ArrowDown': next = Math.min(count - 1, selected + 1); break
      case 'Home': next = 0; break
      case 'End': next = count - 1; break
      default: return
    }
    event.preventDefault()
    if (next !== selected) {
      moveFocus.current = true
      change(next)
    }
  }

  return <div className="date-time-clock-column">
    <span id={id}>{label}</span>
    <div role="listbox" aria-labelledby={id} className="date-time-clock-options" ref={list}>
      {Array.from({ length: count }, (_, number) => <button type="button" role="option" key={number}
        aria-selected={selected === number} tabIndex={selected === number ? 0 : -1}
        ref={selected === number ? initialFocus : undefined} onKeyDown={key} onClick={event => {
          event.currentTarget.focus({ preventScroll: true })
          change(number)
        }}>{clockNumber(number)}</button>)}
    </div>
  </div>
}
