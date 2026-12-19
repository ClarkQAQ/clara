import { Code, ConnectError } from '@connectrpc/connect'
import { Trash2 } from 'lucide-react'
import { useLayoutEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { CalendarEntryKind, type CalendarEntry } from '../../../rpc/cloud/v1/calendar_pb'
import { errorMessage } from '../../../shared/errors/errors'
import { Dialog } from '../../../shared/ui/dialog'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { calendarApi, calendarOperation, type CalendarOperation } from '../calendar-api'
import { calendarEntryTime } from '../calendar-date'
import { CalendarTaskCheck } from '../calendar-entry-list'
import { useReminderTiming, type CalendarDraft } from './use-reminder-timing'

function field(form: FormData, key: string) {
  return String(form.get(key) ?? '')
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
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [conflict, setConflict] = useState<CalendarEntry | 'deleted'>()
  const title = useRef<HTMLInputElement>(null)
  const pending = useRef(false)
  const composing = useRef(false)
  const previouslyActive = useRef(false)
  const attempt = useRef<CalendarOperation>(undefined)
  const editorLabel = draft.entry ? '编辑提醒事项' : '新建提醒事项'
  const active = inline?.active ?? false
  const visible = inline?.visible ?? true
  const completionChange = inline?.completion
  const { fields, timing, dismissDateMenu } = useReminderTiming(draft, !!inline, visible, busy)

  useLayoutEffect(() => {
    const focusTitle = active && !previouslyActive.current
    previouslyActive.current = active
    if (!visible || !active) return
    title.current?.scrollIntoView({ block: 'nearest' })
    if (focusTitle) title.current?.focus({ preventScroll: true })
  }, [active, visible])

  useLayoutEffect(() => {
    if (!completionChange) return
    const { from, entry } = completionChange
    setBase(current => current?.version === from ? entry : current)
    setConflict(current => current && current !== 'deleted' && current.version === from ? entry : current)
  }, [completionChange])

  function dismiss() {
    if (!pending.current && !toggling && !composing.current) close()
  }

  function onKeyDown(event: KeyboardEvent<HTMLFormElement>) {
    if (composing.current || event.nativeEvent.isComposing || event.keyCode === 229 || event.key !== 'Escape') return
    if (dismissDateMenu()) {
      event.preventDefault()
      event.stopPropagation()
    } else if (inline) {
      event.preventDefault()
      event.stopPropagation()
      dismiss()
    }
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
      {fields}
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
