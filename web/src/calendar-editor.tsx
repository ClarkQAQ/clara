import { useRef, useState, type FormEvent } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { CircleCheck, Trash2 } from 'lucide-react'
import type { MessageInitShape } from '@bufbuild/protobuf'
import { calendarApi, calendarOperation, type CalendarOperation } from './calendar-api'
import { calendarDate, calendarEntryTime, calendarIsTask, calendarLocalInput, calendarParseLocal, supportsCalendarTimezone } from './calendar-date'
import { Dialog } from './dialog'
import { DisplayError, errorMessage } from './errors'
import { RoundedTextarea, Switch } from './form-controls'
import { CalendarEntryDataSchema, CalendarEntryKind, type CalendarEntry, type CalendarSettings } from './rpc/clara/v1/calendar_pb'
import { TooltipButton } from './tooltip'

type EntryData = MessageInitShape<typeof CalendarEntryDataSchema>
type TimingMode = 'timedEvent' | 'allDayEvent' | 'dueDate' | 'dueAt' | 'unscheduled'

export type CalendarDraft = {
  kind: CalendarEntryKind
  date: string
  timezone: string
  entry?: CalendarEntry
  scheduleTask?: boolean
}

function field(form: FormData, key: string) {
  return String(form.get(key) ?? '')
}

function draftTiming({ date, timezone, kind, entry, scheduleTask }: CalendarDraft) {
  const timing = entry?.data?.timing?.value
  const startAt = timing?.case === 'timedEvent' ? timing.value.startAt : undefined
  const endAt = timing?.case === 'timedEvent' ? timing.value.endAt : undefined
  const dueAt = timing?.case === 'dueAt' ? timing.value : undefined
  const day = timing?.case === 'allDayEvent' ? timing.value.startDate
    : timing?.case === 'dueDate' ? timing.value
    : startAt !== undefined ? calendarLocalInput(startAt, timezone).slice(0, 10)
    : dueAt !== undefined ? calendarLocalInput(dueAt, timezone).slice(0, 10) : date
  const endDate = timing?.case === 'allDayEvent' ? calendarDate(timing.value.endDate).subtract({ days: 1 }).toString() : day
  const mode: TimingMode = timing?.case ?? (kind === CalendarEntryKind.EVENT ? 'timedEvent' : scheduleTask ? 'dueDate' : 'unscheduled')
  return {
    mode,
    date: day, endDate,
    startTime: startAt !== undefined ? calendarLocalInput(startAt, timezone) : day + 'T09:00',
    endTime: endAt !== undefined ? calendarLocalInput(endAt, timezone) : endDate + 'T10:00',
    dueTime: dueAt !== undefined ? calendarLocalInput(dueAt, timezone) : day + 'T09:00',
    startAt, endAt, dueAt,
  }
}

function entryTiming(form: FormData, mode: TimingMode, timezone: string, original: ReturnType<typeof draftTiming>): EntryData['timing'] {
  switch (mode) {
    case 'timedEvent': {
      const startAt = calendarParseLocal(field(form, 'startAt'), timezone, original.startAt)
      const endAt = calendarParseLocal(field(form, 'endAt'), timezone, original.endAt)
      if (endAt <= startAt) throw new DisplayError('结束时间必须晚于开始时间。')
      return { value: { case: mode, value: { startAt, endAt } } }
    }
    case 'allDayEvent': {
      const startDate = calendarDate(field(form, 'startDate'))
      const lastDate = calendarDate(field(form, 'endDate'))
      if (lastDate.toString() < startDate.toString()) throw new DisplayError('结束日期不能早于开始日期。')
      return { value: { case: mode, value: { startDate: startDate.toString(), endDate: lastDate.add({ days: 1 }).toString() } } }
    }
    case 'dueAt': return { value: { case: mode, value: calendarParseLocal(field(form, 'dueAt'), timezone, original.dueAt) } }
    case 'dueDate': return { value: { case: mode, value: calendarDate(field(form, 'dueDate')).toString() } }
    case 'unscheduled': return undefined
  }
}

export function CalendarEditor({ draft, close, saved, refresh, remove, toggle, toggling }: {
  draft: CalendarDraft
  close: () => void
  saved: () => Promise<void>
  refresh: () => void
  remove: (entry: CalendarEntry) => void
  toggle: (entry: CalendarEntry) => Promise<CalendarEntry | undefined>
  toggling: boolean
}) {
  const task = draft.kind === CalendarEntryKind.TASK
  const name = task ? '待办' : '日程'
  const [base, setBase] = useState(draft.entry)
  const [original] = useState(() => draftTiming(draft))
  const [mode, setMode] = useState<TimingMode>(original.mode)
  const [date, setDate] = useState(original.date)
  const [endDate, setEndDate] = useState(original.endDate)
  const [startTime, setStartTime] = useState(original.startTime)
  const [endTime, setEndTime] = useState(original.endTime)
  const [dueTime, setDueTime] = useState(original.dueTime)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [conflict, setConflict] = useState<CalendarEntry | 'deleted'>()
  const title = useRef<HTMLInputElement>(null)
  const pending = useRef(false)
  const attempt = useRef<CalendarOperation>(undefined)

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current || conflict) return
    const form = new FormData(event.currentTarget)
    const trimmed = field(form, 'title').trim()
    if (!trimmed) {
      setError('请输入标题。')
      title.current?.focus()
      return
    }
    pending.current = true
    setBusy(true)
    setError('')
    try {
      const data = { kind: draft.kind, title: trimmed, notes: field(form, 'notes'), location: field(form, 'location'),
        timing: entryTiming(form, mode, draft.timezone, original) }
      const input = base ? { id: base.id, version: base.version, data } : { data }
      attempt.current = calendarOperation(input, attempt.current)
      if (base) await calendarApi.updateCalendarEntry({ id: base.id, version: base.version, data, operationId: attempt.current.id })
      else await calendarApi.createCalendarEntry({ data, operationId: attempt.current.id })
      await saved()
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
      setBusy(false)
    }
  }

  async function toggleCompletion(entry: CalendarEntry) {
    const updated = await toggle(entry)
    if (updated) {
      if (updated.version === entry.version + 1n) setBase(updated)
      else setConflict(updated)
    }
  }

  const headerActions = base && <>
    {task && <TooltipButton type="button" className="icon" label={base.completedAt !== undefined ? '重新打开待办' : '完成待办'}
      aria-pressed={base.completedAt !== undefined} disabled={busy || toggling || !!conflict} onClick={() => void toggleCompletion(base)}>
      <CircleCheck aria-hidden="true" />
    </TooltipButton>}
    <TooltipButton type="button" className="icon calendar-delete" label={'删除' + name} disabled={busy || toggling || !!conflict}
      onClick={() => remove(base)}><Trash2 aria-hidden="true" /></TooltipButton>
  </>

  return <Dialog title={(draft.entry ? '编辑' : '新建') + name} className="calendar-dialog" initialFocus={title}
    headerActions={headerActions} close={close} closeDisabled={busy || toggling}>
    <form className="work-form calendar-form" onSubmit={event => void save(event)}>
      <label>标题<input ref={title} name="title" defaultValue={draft.entry?.data?.title} required disabled={busy} /></label>
      {task ? <label>到期<select value={mode} disabled={busy} onChange={event => setMode(event.target.value as TimingMode)}>
        <option value="unscheduled">无日期</option><option value="dueDate">日期</option><option value="dueAt">日期和时间</option>
      </select></label> :
        <Switch label="全天" checked={mode === 'allDayEvent'} disabled={busy} onChange={event => {
          if (event.target.checked) {
            setDate(startTime.slice(0, 10) || date)
            setEndDate(endTime.slice(0, 10) || endDate)
            setMode('allDayEvent')
          } else {
            setStartTime((date || original.date) + 'T' + (startTime.slice(11) || '09:00'))
            setEndTime((endDate || original.endDate) + 'T' + (endTime.slice(11) || '10:00'))
            setMode('timedEvent')
          }
        }} />}
      <div className="calendar-form-dates">
        {mode === 'timedEvent' && <>
          <label>开始时间<input name="startAt" type="datetime-local" value={startTime} required disabled={busy} onChange={event => {
            const next = event.target.value
            if (next && endTime <= next) setEndTime(next.slice(0, 10) + 'T' + endTime.slice(11))
            setStartTime(next)
          }} /></label>
          <label>结束时间<input name="endAt" type="datetime-local" value={endTime} required disabled={busy} onChange={event => setEndTime(event.target.value)} /></label>
        </>}
        {mode === 'allDayEvent' && <>
          <label>开始日期<input name="startDate" type="date" value={date} required disabled={busy} onChange={event => {
            const next = event.target.value
            if (next && next > endDate) setEndDate(next)
            setDate(next)
          }} /></label>
          <label>结束日期<input name="endDate" type="date" value={endDate} required disabled={busy} onChange={event => setEndDate(event.target.value)} /></label>
        </>}
        {mode === 'dueDate' && <label>到期日期<input name="dueDate" type="date" value={date} required disabled={busy}
          onChange={event => {setDate(event.target.value); setDueTime(event.target.value + 'T' + dueTime.slice(11))}} /></label>}
        {mode === 'dueAt' && <label>到期时间<input name="dueAt" type="datetime-local" value={dueTime} required disabled={busy}
          onChange={event => {setDueTime(event.target.value); setDate(event.target.value.slice(0, 10))}} /></label>}
      </div>
      {!task && <label>地点<input name="location" disabled={busy} defaultValue={draft.entry?.data?.location} /></label>}
      <label>备注<RoundedTextarea name="notes" rows={3} disabled={busy} defaultValue={draft.entry?.data?.notes} /></label>
      {error && <p role="alert" className="error">{error}</p>}
      {conflict && <div className="calendar-conflict" role="status">
        {conflict === 'deleted' ? <><p>{name}已被删除。</p><button className="chip" type="button" onClick={() => {
          setBase(undefined)
          setConflict(undefined)
        }}>另存为新{name}</button></> : <>
          <p>{name}已更新。当前版本为「{conflict.data?.title}」。</p>
          <small>{[calendarEntryTime(conflict, draft.timezone), conflict.data?.location, conflict.data?.notes,
            calendarIsTask(conflict) && conflict.completedAt !== undefined ? '已完成' : ''].filter(Boolean).join(' · ')}</small>
          <button className="chip" type="button" onClick={() => {setBase(conflict);setConflict(undefined)}}>使用我的版本</button>
        </>}
      </div>}
      <div className="dialog-actions">
        <button className="chip" type="button" disabled={busy || toggling} onClick={close}>取消</button>
        <button className="primary" disabled={busy || toggling || !!conflict}>{busy ? '正在保存…' : '保存'}</button>
      </div>
    </form>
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
  const timezones = useRef<HTMLInputElement>(null)
  const pending = useRef(false)

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current || latest) return
    const fields = new FormData(event.currentTarget)
    const timezone = field(fields, 'timezone').trim()
    if (!supportsCalendarTimezone(timezone)) {
      setError('请选择此浏览器支持的时区。')
      timezones.current?.focus()
      return
    }
    pending.current = true
    setBusy(true)
    setError('')
    try {
      const result = await calendarApi.updateCalendarSettings({ version, timezone, showLunar: fields.has('lunar') })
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

  const zones = ['UTC', ...(Intl.supportedValuesOf?.('timeZone') ?? [])]

  return <Dialog title="日历设置" initialFocus={timezones} close={close} closeDisabled={busy} className="calendar-dialog">
    <form className="work-form calendar-form" onSubmit={event => void save(event)}>
      <label>时区<input ref={timezones} name="timezone" list="calendar-timezones" defaultValue={settings.timezone} required disabled={busy} /></label>
      <datalist id="calendar-timezones">{zones.map(timezone => <option key={timezone} value={timezone} />)}</datalist>
      <Switch label="显示农历" name="lunar" defaultChecked={settings.showLunar} disabled={busy} />
      {error && <p className="error" role="alert">{error}</p>}
      {latest && <div className="calendar-conflict" role="status">
        <p>设置已更新。当前时区为 {latest.timezone}，农历已{latest.showLunar ? '开启' : '关闭'}。</p>
        <button type="button" className="chip" onClick={() => {setVersion(latest.version);setLatest(undefined)}}>保留我的设置</button>
      </div>}
      <div className="dialog-actions">
        <button className="chip" type="button" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy || !!latest}>{busy ? '正在保存…' : '保存'}</button>
      </div>
    </form>
  </Dialog>
}
