import { Code, ConnectError } from '@connectrpc/connect'
import { useRef, useState } from 'react'
import type { CalendarEntry } from '../../../web/src/rpc/cloud/v1/calendar_pb'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { calendarApi, calendarOperation, type CalendarOperation } from './calendar-api'
import type { useReminderDrafts } from './use-reminder-drafts'

type DeleteEntry = { entry: CalendarEntry; closeEditor: () => void }

export function useReminderActions(
  refreshList: (quiet: boolean) => Promise<void>,
  { focusAfterAction, syncCompletion }: Pick<ReturnType<typeof useReminderDrafts>, 'focusAfterAction' | 'syncCompletion'>,
) {
  const report = useErrorReporter()
  const [deleteEntry, setDeleteEntry] = useState<DeleteEntry>()
  const [pending, setPending] = useState<ReadonlySet<string>>(new Set())
  const toggleOperations = useRef(new Map<string, CalendarOperation>())
  const deleteOperation = useRef<CalendarOperation>(undefined)
  const inFlight = useRef(new Set<string>())

  async function toggle(entry: CalendarEntry, trigger?: HTMLButtonElement) {
    const id = entry.id
    if (inFlight.current.has(id)) return
    inFlight.current.add(id)
    setPending(new Set(inFlight.current))
    try {
      const completed = entry.completedAt === undefined
      const input = { id, version: entry.version, completed }
      const operation = calendarOperation(input, toggleOperations.current.get(id))
      toggleOperations.current.set(id, operation)
      const changed = await calendarApi.setCalendarTaskCompleted({ ...input, operationId: operation.id })
      toggleOperations.current.delete(id)
      const updated = { ...entry, version: changed.version, completedAt: completed ? BigInt(Date.now()) : undefined }
      if (trigger && changed.version === entry.version + 1n) syncCompletion(entry.version, updated)
      await refreshList(true)
      return updated
    } catch (reason) {
      report(reason)
      const code = ConnectError.from(reason).code
      if (code === Code.Aborted || code === Code.NotFound) void refreshList(true)
    } finally {
      inFlight.current.delete(id)
      setPending(new Set(inFlight.current))
      if (trigger && (document.activeElement === trigger || document.activeElement === document.body)) focusAfterAction(trigger)
    }
  }

  async function remove({ entry, closeEditor }: DeleteEntry) {
    const input = { id: entry.id, version: entry.version }
    deleteOperation.current = calendarOperation(input, deleteOperation.current)
    try {
      await calendarApi.deleteCalendarEntry({ ...input, operationId: deleteOperation.current.id })
      deleteOperation.current = undefined
      await refreshList(true)
      closeEditor()
    } catch (reason) {
      const code = ConnectError.from(reason).code
      if (code === Code.Aborted || code === Code.NotFound) void refreshList(true)
      throw reason
    }
  }

  return { pending, toggle, remove, deleteEntry, setDeleteEntry }
}
