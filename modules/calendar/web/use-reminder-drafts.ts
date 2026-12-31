import { useLayoutEffect, useRef, useState } from 'react'
import type { CalendarEntry } from '../../../web/src/rpc/cloud/v1/calendar_pb'
import type { InlineCalendarEditor } from './editor/calendar-editor'
import type { CalendarDraft } from './editor/use-reminder-timing'

type InlineDraft = { draft: CalendarDraft; index: number; saving?: boolean; completion?: InlineCalendarEditor['completion'] }
type InlineEditors = { active?: string; drafts: ReadonlyMap<string, InlineDraft>; focus?: { id?: string } }

export function useReminderDrafts() {
  const [inline, setInline] = useState<InlineEditors>(() => ({ drafts: new Map() }))
  const createButton = useRef<HTMLButtonElement>(null)
  const reminderCollection = useRef<HTMLDivElement>(null)

  function focusAfterAction(trigger: HTMLButtonElement | null) {
    requestAnimationFrame(() => {
      const button = trigger?.isConnected && !trigger.disabled ? trigger : createButton.current
      button?.focus({ preventScroll: true })
    })
  }

  const inlineFocus = inline.focus
  useLayoutEffect(() => {
    if (!inlineFocus) return
    const frame = requestAnimationFrame(() => {
      const collection = reminderCollection.current
      if (!collection || collection.hidden || document.activeElement !== document.body) return
      const row = inlineFocus.id && collection.querySelector<HTMLButtonElement>(`[data-entry-id="${CSS.escape(inlineFocus.id)}"]`)
      const target = row || createButton.current
      target?.focus({ preventScroll: true })
    })
    return () => cancelAnimationFrame(frame)
  }, [inlineFocus])

  function closeInlineEditor(key: string, draft: CalendarDraft, id?: string) {
    setInline(current => {
      if (current.drafts.get(key)?.draft !== draft) return current
      const drafts = new Map(current.drafts)
      drafts.delete(key)
      return current.active === key ? { drafts, focus: { id } } : { ...current, drafts }
    })
  }

  function selectInlineEditor(draft: CalendarDraft, index: number) {
    const key = draft.entry?.id ?? ''
    if (inline.active === key) {
      const title = reminderCollection.current?.querySelector<HTMLInputElement>('[data-editing] input[name="title"]')
      title?.focus({ preventScroll: true })
      title?.scrollIntoView({ block: 'nearest' })
      return
    }
    setInline(current => ({ active: key, drafts: current.drafts.has(key)
      ? current.drafts : new Map(current.drafts).set(key, { draft, index }) }))
  }

  function setInlineSaving(key: string, draft: CalendarDraft, saving: boolean) {
    setInline(current => {
      const state = current.drafts.get(key)
      if (!state || state.draft !== draft) return current
      return { ...current, drafts: new Map(current.drafts).set(key, { ...state, saving }) }
    })
  }

  function syncCompletion(from: bigint, entry: CalendarEntry) {
    setInline(current => {
      const state = current.drafts.get(entry.id)
      if (!state) return current
      const completion = { from, entry }
      return { ...current, drafts: new Map(current.drafts).set(entry.id, { ...state, completion }) }
    })
  }

  return {
    inline, createButton, reminderCollection, focusAfterAction, closeInlineEditor, selectInlineEditor, setInlineSaving, syncCompletion,
  }
}
