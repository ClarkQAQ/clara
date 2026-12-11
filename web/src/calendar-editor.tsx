import { useId, useLayoutEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { CalendarDays, Trash2 } from 'lucide-react'
import type { MessageInitShape } from '@bufbuild/protobuf'
import { calendarApi, calendarOperation, type CalendarOperation } from './calendar-api'
import { calendarDate, calendarDateLabel, calendarEntryTime, calendarLocalInput, calendarParseLocal, calendarReminderDateOptions, calendarToday } from './calendar-date'
import { CalendarTaskCheck } from './calendar-views'
import { DateTimePicker } from './date-time-picker'
import { Dialog } from './dialog'
import { errorMessage } from './errors'
import { Switch } from './form-controls'
import { CalendarEntryDataSchema, CalendarEntryKind, type CalendarEntry, type CalendarSettings } from './rpc/cloud/v1/calendar_pb'
import { SidebarMenu, type SidebarMenuItem } from './sidebar-menu'
import { TooltipButton } from './tooltip'

type EntryData = MessageInitShape<typeof CalendarEntryDataSchema>

export type CalendarDraft = {
  defaultDueDate?: boolean
  date: string
  timezone: string
  entry?: CalendarEntry
}

function field(form: FormData, key: string) {
  return String(form.get(key) ?? '')
}

function draftTiming({ date, timezone, entry, defaultDueDate }: CalendarDraft) {
  const timing = entry?.data?.timing?.value
  if (timing?.case === 'dueAt') {
    const [date, time] = calendarLocalInput(timing.value, timezone).split('T')
    return { date, time, dueAt: timing.value }
  }
  return { date: timing?.case === 'dueDate' ? timing.value : defaultDueDate && !entry ? date : '', time: '' }
}

export type InlineCalendarEditor = {
  active: boolean
  visible: boolean
  completion?: { from: bigint; entry: CalendarEntry }
  saving: (saving: boolean) => void
}

export function CalendarEditor({ draft, inline, close, saved, refresh, remove, toggle, toggling }: {
  draft: CalendarDraft
  inline?: InlineCalendarEditor
  close: () => void
  saved: (id: string) => Promise<void>
  refresh: () => void
  remove: (entry: CalendarEntry) => void
  toggle: (entry: CalendarEntry) => Promise<CalendarEntry | undefined>
  toggling: boolean
}) {
  const [base, setBase] = useState(draft.entry)
  const [original] = useState(() => draftTiming(draft))
  const [date, setDate] = useState(original.date)
  const [time, setTime] = useState(original.time)
  const [dateMenu, setDateMenu] = useState<HTMLButtonElement | null>(null)
  const [customDate, setCustomDate] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [conflict, setConflict] = useState<CalendarEntry | 'deleted'>()
  const title = useRef<HTMLInputElement>(null)
  const dateButton = useRef<HTMLButtonElement>(null)
  const dateField = useRef<HTMLInputElement>(null)
  const dateFields = useRef<HTMLDivElement>(null)
  const pending = useRef(false)
  const composing = useRef(false)
  const previouslyActive = useRef(false)
  const attempt = useRef<CalendarOperation>(undefined)
  const dateMenuId = useId()
  const editorLabel = draft.entry ? '编辑提醒事项' : '新建提醒事项'
  const active = inline?.active ?? false
  const visible = inline?.visible ?? true
  const completionChange = inline?.completion

  useLayoutEffect(() => {
    const focusTitle = active && !previouslyActive.current
    previouslyActive.current = active
    if (!visible) {
      setDateMenu(null)
      return
    }
    if (!active) return
    title.current?.scrollIntoView({ block: 'nearest' })
    if (focusTitle) title.current?.focus({ preventScroll: true })
  }, [active, visible])

  useLayoutEffect(() => {
    if (!completionChange) return
    const { from, entry } = completionChange
    setBase(current => current?.version === from ? entry : current)
    setConflict(current => current && current !== 'deleted' && current.version === from ? entry : current)
  }, [completionChange])

  useLayoutEffect(() => {
    if (customDate) dateField.current?.focus()
  }, [customDate])

  function dismiss() {
    if (!pending.current && !toggling && !composing.current) close()
  }

  function onKeyDown(event: KeyboardEvent<HTMLFormElement>) {
    if (composing.current || event.nativeEvent.isComposing || event.keyCode === 229 || event.key !== 'Escape') return
    if (dateMenu || dateFields.current?.contains(document.activeElement)) {
      event.preventDefault()
      event.stopPropagation()
      setDateMenu(null)
      dateButton.current?.focus({ preventScroll: true })
    } else if (inline) {
      event.preventDefault()
      event.stopPropagation()
      dismiss()
    }
  }

  function chooseDate(value: string) {
    setDate(value)
    if (!value) setTime('')
    setCustomDate(false)
    setDateMenu(null)
    dateButton.current?.focus({ preventScroll: true })
  }

  function chooseCustomDate() {
    setDateMenu(null)
    if (!date) setDate(draft.date)
    if (customDate) dateField.current?.focus()
    else setCustomDate(true)
  }

  function timing(): EntryData['timing'] {
    if (!date) return undefined
    if (!time) return { value: { case: 'dueDate', value: calendarDate(date).toString() } }
    return { value: { case: 'dueAt', value: calendarParseLocal(date + 'T' + time, draft.timezone, original.dueAt) } }
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current || toggling || conflict || composing.current) return
    const form = new FormData(event.currentTarget)
    const trimmed = field(form, 'title').trim()
    if (!trimmed) {
      setError('请输入标题。')
      title.current?.focus()
      return
    }
    pending.current = true
    inline?.saving(true)
    setBusy(true)
    setError('')
    try {
      const data = { kind: CalendarEntryKind.TASK, title: trimmed, notes: field(form, 'notes'), timing: timing() }
      const input = base ? { id: base.id, version: base.version, data } : { data }
      attempt.current = calendarOperation(input, attempt.current)
      const result = base
        ? await calendarApi.updateCalendarEntry({ id: base.id, version: base.version, data, operationId: attempt.current.id })
        : await calendarApi.createCalendarEntry({ data, operationId: attempt.current.id })
      await saved(result.id)
    } catch (reason) {
      const code = ConnectError.from(reason).code
      if (base && (code === Code.Aborted || code === Code.NotFound)) {
        refresh()
        try {
          if (code === Code.NotFound) setConflict('deleted')
          else setConflict(await calendarApi.getCalendarEntry({ id: base.id }))
        } catch (loadError) {
          if (ConnectError.from(loadError).code === Code.NotFound) setConflict('deleted')
          else setError(errorMessage(loadError))
        }
      } else setError(errorMessage(reason))
    } finally {
      pending.current = false
      inline?.saving(false)
      setBusy(false)
    }
  }

  async function toggleCompletion(entry: CalendarEntry, trigger: HTMLButtonElement) {
    if (pending.current || toggling || conflict) return
    pending.current = true
    try {
      const updated = await toggle(entry)
      if (updated) {
        if (updated.version === entry.version + 1n) setBase(updated)
        else setConflict(updated)
      }
    } finally {
      pending.current = false
      requestAnimationFrame(() => {
        if (document.activeElement === document.body && trigger.getClientRects().length && !trigger.disabled) {
          trigger.focus({ preventScroll: true })
        }
      })
    }
  }

  const completion = base && <CalendarTaskCheck entry={base} busy={busy || toggling || !!conflict}
    onClick={event => void toggleCompletion(base, event.currentTarget)} />
  const deleteAction = base && <TooltipButton type="button" className="icon calendar-delete" label="删除提醒事项"
    disabled={busy || toggling || !!conflict} onClick={() => remove(base)}><Trash2 aria-hidden="true" /></TooltipButton>
  const actions = <div className="calendar-reminder-actions">
    {inline && deleteAction}
    <button className="chip" type="button" disabled={busy || toggling} onClick={dismiss}>取消</button>
    <button type="submit" className="primary" disabled={busy || toggling || !!conflict}>{busy ? '正在保存…' : '保存'}</button>
  </div>
  const dateLabel = date ? [calendarDateLabel(calendarDate(date), true), time].filter(Boolean).join(' ') : '添加日期'
  const menuItems: SidebarMenuItem[] = !dateMenu || !visible ? [] : [
    { id: 'none', label: '无', icon: <CalendarDays aria-hidden="true" />, action: () => chooseDate('') },
    ...calendarReminderDateOptions(calendarDate(calendarToday(draft.timezone))).map(option => ({
      id: option.id, label: option.label, description: option.date.toString(),
      icon: <CalendarDays aria-hidden="true" />, action: () => chooseDate(option.date.toString()),
    })),
    { id: 'custom', label: '自定义…', separated: true, icon: <CalendarDays aria-hidden="true" />, action: chooseCustomDate },
  ]

  const form = <form className="work-form calendar-form" data-inline={!!inline || undefined} hidden={!visible}
    aria-label={inline ? editorLabel : undefined}
    onSubmit={event => void save(event)} onKeyDown={onKeyDown}
    onCompositionStart={() => { composing.current = true }} onCompositionEnd={() => { composing.current = false }}>
    {inline && (completion || <span className="calendar-task-placeholder" aria-hidden="true" />)}
    <div className="calendar-reminder-body">
      <div className="calendar-reminder-fields">
        <input className="calendar-reminder-title" ref={title} name="title" aria-label="标题" placeholder="标题"
          defaultValue={draft.entry?.data?.title} required disabled={busy} />
        <textarea className="calendar-reminder-notes" name="notes" aria-label="备注" placeholder="备注" rows={inline ? 1 : 3}
          defaultValue={draft.entry?.data?.notes} disabled={busy} />
      </div>
      <div className="calendar-reminder-tools">
        <button type="button" className="chip calendar-reminder-date" ref={dateButton} aria-haspopup="menu"
          aria-expanded={!!dateMenu && visible} aria-controls={dateMenu && visible ? dateMenuId : undefined} disabled={busy}
          onClick={event => setDateMenu(dateMenu ? null : event.currentTarget)} onKeyDown={event => {
            if (event.key === 'ArrowDown' && !dateMenu) {
              event.preventDefault()
              setDateMenu(event.currentTarget)
            }
          }}><CalendarDays aria-hidden="true" />{dateLabel}</button>
        {dateMenu && visible && <SidebarMenu anchor={dateMenu} close={() => setDateMenu(null)} id={dateMenuId} label="截止日期"
          items={menuItems} className="calendar-date-menu" clipWithin={inline ? '.calendar-collection' : '.dialog-content'}
          portal={dateMenu.closest('dialog') ?? undefined} />}
      </div>
      {customDate && <div className="calendar-reminder-custom-date" ref={dateFields}>
        <DateTimePicker mode="date" label="日期" ref={dateField} timezone={draft.timezone} value={date}
          onChange={setDate} required disabled={busy || !visible} />
        <DateTimePicker mode="time" label="时间（可选）" value={time} onChange={setTime} disabled={busy || !visible} />
      </div>}
      {error && <p role="alert" className="error">{error}</p>}
      {conflict && <div className="calendar-conflict" role="status">
        {conflict === 'deleted' ? <><p>提醒事项已被删除。</p><button className="chip" type="button" onClick={() => {
          setBase(undefined)
          setConflict(undefined)
        }}>另存为新提醒事项</button></> : <>
          <p>提醒事项已更新。当前版本为「{conflict.data?.title}」。</p>
          <small>{[calendarEntryTime(conflict, draft.timezone), conflict.data?.notes,
            conflict.completedAt !== undefined ? '已完成' : ''].filter(Boolean).join(' · ')}</small>
          <button className="chip" type="button" onClick={() => {setBase(conflict);setConflict(undefined)}}>使用我的版本</button>
        </>}
      </div>}
      {actions}
    </div>
  </form>

  if (inline) return form
  return <Dialog title={editorLabel} className="calendar-dialog" initialFocus={title}
    headerActions={base && <>{completion}{deleteAction}</>} close={dismiss} closeDisabled={busy || toggling}>
    {form}
  </Dialog>
}

export function CalendarSettingsEditor({ settings, close, saved }: {
  settings: CalendarSettings
  close: () => void
  saved: (settings: CalendarSettings) => void
}) {
  const [version, setVersion] = useState(settings.version)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [latest, setLatest] = useState<CalendarSettings>()
  const lunar = useRef<HTMLInputElement>(null)
  const pending = useRef(false)

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current || latest) return
    const fields = new FormData(event.currentTarget)
    pending.current = true
    setBusy(true)
    setError('')
    try {
      const result = await calendarApi.updateCalendarSettings({ version, showLunar: fields.has('lunar') })
      saved(result)
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted) {
        try { setLatest(await calendarApi.getCalendarSettings({})) }
        catch (loadError) { setError(errorMessage(loadError)) }
      } else setError(errorMessage(reason))
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  return <Dialog title="日历设置" initialFocus={lunar} close={close} closeDisabled={busy} className="calendar-dialog">
    <form className="work-form calendar-form" onSubmit={event => void save(event)}>
      <Switch ref={lunar} label="显示农历" name="lunar" defaultChecked={settings.showLunar} disabled={busy} />
      {error && <p className="error" role="alert">{error}</p>}
      {latest && <div className="calendar-conflict" role="status">
        <p>日历设置已更新，农历已{latest.showLunar ? '开启' : '关闭'}。</p>
        <button type="button" className="chip" onClick={() => {setVersion(latest.version);setLatest(undefined)}}>保留我的设置</button>
      </div>}
      <div className="dialog-actions">
        <button className="chip" type="button" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy || !!latest}>{busy ? '正在保存…' : '保存'}</button>
      </div>
    </form>
  </Dialog>
}
