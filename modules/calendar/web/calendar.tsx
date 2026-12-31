import { locale, t } from '../../../web/src/shared/i18n'
import { ChevronLeft, ChevronRight, Settings2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import type { CalendarEntry } from '../../../web/src/rpc/cloud/v1/calendar_pb'
import { ConfirmAction } from '../../../web/src/shared/ui/dialog'
import { PanelStatus } from '../../../web/src/shared/ui/forms/panels'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import { WorkspaceCreateButton, WorkspacePageHeader, WorkspacePageSearch } from '../../../web/src/shared/ui/workspace-page'
import { calendarDateLabel, type CalendarDate } from '../../../web/src/shared/lib/calendar-date'
import { calendarEntriesByDay, calendarShift, calendarViewLabel, type CalendarView } from './calendar-date'
import type { InlineCalendarEditor } from './editor/calendar-editor'
import { CalendarEditor } from './editor/modules.gen'
import type { CalendarDraft } from './editor/use-reminder-timing'
import { CalendarEntryList } from './calendar-entry-list'
import { reminderFilters, type ReminderFilter } from './calendar-query'
import type { CalendarSection } from './calendar-route'
import { CalendarSettingsEditor } from './editor/calendar-settings-editor'
import { CalendarMonth, CalendarTimeline, CalendarYear } from './calendar-views'
import { emptySearch, useCalendarData } from './use-calendar-data'
import { useReminderActions } from './use-reminder-actions'
import { useReminderDrafts } from './use-reminder-drafts'

const views = { day: 'calendar.view.day', week: 'calendar.view.week', month: 'calendar.view.month', year: 'calendar.view.year' } as const
const viewKeys = Object.keys(views) as CalendarView[]

type DialogDraft = { draft: CalendarDraft; trigger: HTMLButtonElement | null }

type CalendarPageProps = {
  date?: string
  select: (date: string) => void
  view: CalendarView
  setView: (view: CalendarView) => void
  section: CalendarSection
  choose: (section: CalendarSection) => void
}

export function CalendarPage({ date: selection, select, view, setView, section, choose }: CalendarPageProps) {
  const reminders = section === 'reminders'
  const searchLabel = t('calendar.search')
  const {
    settingsPanel, settings, saveSettings, requestedTimezone, timezoneLoaded, unsupportedTimezone, timezone,
    now, today, date, lunar, search, reminderFilter, setReminderFilter, list, result, entries, nextCursor, moreBusy, loadMore,
  } = useCalendarData(section, selection, view)
  const { query, searchInput, updateSearch, submitSearch } = search
  const drafts = useReminderDrafts()
  const { inline, createButton, reminderCollection, focusAfterAction, closeInlineEditor, selectInlineEditor, setInlineSaving } = drafts
  const { pending, toggle, remove, deleteEntry, setDeleteEntry } = useReminderActions(list.refresh, drafts)
  const [dialogDraft, setDialogDraft] = useState<DialogDraft>()
  const [settingsOpen, setSettingsOpen] = useState(false)

  useEffect(() => {
    if (!reminders) return
    setDialogDraft(undefined)
    setSettingsOpen(false)
  }, [reminders])

  function closeDialogEditor(state: DialogDraft) {
    setDialogDraft(current => current === state ? undefined : current)
    if (reminderCollection.current?.hidden) focusAfterAction(state.trigger)
  }

  function open(entry: CalendarEntry, trigger: HTMLButtonElement) {
    const draft = { entry, date: reminders ? today : date.toString(), timezone }
    if (!reminders) setDialogDraft({ draft, trigger })
    else selectInlineEditor(draft, entries.indexOf(entry))
  }

  function create() {
    const draft = { defaultDueDate: !reminders, timezone, date: reminders ? today : date.toString() }
    if (!reminders) setDialogDraft({ draft, trigger: createButton.current })
    else selectInlineEditor(draft, entries.length)
  }

  function selectDay(day: CalendarDate) {
    select(day.toString())
  }

  function editor(draft: CalendarDraft, close: (id?: string) => void, inlineEditor?: InlineCalendarEditor) {
    return <CalendarEditor draft={draft} inline={inlineEditor}
      close={() => close(draft.entry?.id)} refresh={() => { void list.refresh(true) }} saved={async id => {
        await list.refresh(true)
        close(id)
      }} remove={entry => setDeleteEntry({ entry, closeEditor: () => close() })} toggle={toggle}
      toggling={!!draft.entry && pending.has(draft.entry.id)} />
  }

  const viewProps = { date, today, timezone, entries, open, select: selectDay, lunar }
  const listProps = { timezone, open }
  const showAgenda = !reminders && !query && view !== 'year'
  const agendaEntries = showAgenda ? calendarEntriesByDay(entries, [date], timezone).get(date.toString()) ?? [] : []
  const emptyMessage = query ? t('calendar.noMatch') : t('calendar.empty')
  const inlineRows = Array.from(inline.drafts, ([key, state]) => {
    const active = inline.active === key
    return [key, {
      entry: state.draft.entry,
      index: state.index,
      saving: state.saving,
      editor: editor(state.draft, id => closeInlineEditor(key, state.draft, id), {
        active,
        visible: active && reminders && !unsupportedTimezone,
        completion: state.completion,
        saving: value => setInlineSaving(key, state.draft, value),
      }),
    }] as const
  })

  return <section className="workspace-page calendar-workspace" data-section={section} aria-label={t('calendar.title')}>
    <WorkspacePageHeader heading={<h1>{t('calendar.title')}</h1>} actions={<>
      <TooltipButton type="button" className="icon calendar-settings" label={t('calendar.settings')} disabled={!settings}
        onClick={() => setSettingsOpen(true)}><Settings2 aria-hidden="true" /></TooltipButton>
      <form className="workspace-page-search-form" onSubmit={submitSearch}>
        <WorkspacePageSearch aria-label={searchLabel} value={searchInput} disabled={unsupportedTimezone} onChange={event => {
          const input = event.target.value
          updateSearch(input.trim() ? { input } : { input, query: '' })
        }} onKeyDown={event => {
          if (event.key === 'Escape' && !event.nativeEvent.isComposing) {
            event.preventDefault()
            updateSearch(emptySearch)
          }
        }} />
      </form>
      <WorkspaceCreateButton ref={createButton} aria-label={t('calendar.add')} aria-haspopup={reminders ? undefined : 'dialog'}
        disabled={!timezoneLoaded || unsupportedTimezone} onClick={create}>{t('common.add')}</WorkspaceCreateButton>
    </>} />
    <div className="calendar-segment reminder-views" role="group" aria-label={t('calendar.view.reminders')}>
      <button type="button" aria-pressed={reminders} onClick={() => choose('reminders')}>{t('calendar.view.list')}</button>
      <button type="button" aria-pressed={!reminders} onClick={() => choose('calendar')}>{t('calendar.view.calendar')}</button>
    </div>
    {!unsupportedTimezone && !reminders && !query && <div className="calendar-navigation">
      <div className="calendar-step">
        <strong>{viewKeys.map(key => <span key={key} aria-hidden={view !== key}>{calendarViewLabel(date, key)}</span>)}</strong>
        <TooltipButton type="button" className="icon" label={t('calendar.previous', { view: t(views[view]).toLowerCase() })} onClick={() => selectDay(calendarShift(date, view, -1))}>
          <ChevronLeft aria-hidden="true" />
        </TooltipButton>
        <button className="chip" type="button" onClick={() => select(today)}>{t('common.today')}</button>
        <TooltipButton type="button" className="icon" label={t('calendar.next', { view: t(views[view]).toLowerCase() })} onClick={() => selectDay(calendarShift(date, view, 1))}>
          <ChevronRight aria-hidden="true" />
        </TooltipButton>
      </div>
      <div className="calendar-segment" role="group" aria-label={t('calendar.view.select')}>
        {viewKeys.map(key => <button type="button" aria-pressed={view === key} key={key}
          onClick={() => setView(key)}>{t(views[key])}</button>)}
      </div>
    </div>}
    {!unsupportedTimezone && reminders && <div className="calendar-navigation">
      <div className="calendar-segment reminder-filters" role="group" aria-label={t('calendar.filter')}>
        {(Object.keys(reminderFilters) as ReminderFilter[]).map(key => <button key={key} type="button" aria-pressed={reminderFilter === key}
          onClick={() => setReminderFilter(key)}>{t(reminderFilters[key])}</button>)}
      </div>
    </div>}
    <div className="calendar-status">{unsupportedTimezone
      ? <p className="error" role="alert">{t('calendar.unsupportedZone', { timezone: requestedTimezone })}</p>
      : <PanelStatus busy={list.busy || (!result && !list.error)}
        error={list.error || settingsPanel.error} refresh={() => { void list.refresh(); void settingsPanel.refresh() }} />}</div>
    <div ref={reminderCollection} className="calendar-collection" hidden={!reminders || unsupportedTimezone}>
      <CalendarEntryList {...listProps} entries={reminders ? entries : []} empty={reminders && result ? emptyMessage : undefined}
        taskControls={{ pending, toggle }} inline={{ active: inline.active, drafts: new Map(inlineRows) }} />
      {reminders && nextCursor && <button type="button" className="chip calendar-more" disabled={moreBusy}
        onClick={() => void loadMore()}>{moreBusy ? t('common.loading') : t('calendar.moreResults')}</button>}
    </div>
    {!unsupportedTimezone && !reminders && (query ? <div className="calendar-collection">
      <CalendarEntryList {...listProps} entries={entries} empty={result && emptyMessage} taskControls={{ pending, toggle }} />
      {nextCursor && <button type="button" className="chip calendar-more" disabled={moreBusy}
        onClick={() => void loadMore()}>{moreBusy ? t('common.loading') : t('calendar.moreResults')}</button>}
    </div> : <div className="calendar-content" data-agenda={showAgenda || undefined} data-view={view}>
      {view === 'month' ? <CalendarMonth {...viewProps} />
        : view === 'year' ? <CalendarYear {...viewProps} select={day => { selectDay(day); setView('month') }} />
        : <CalendarTimeline {...viewProps} view={view} now={now} />}
      {showAgenda && <aside className="calendar-agenda" aria-label={t('calendar.agenda')}>
        <h2>{calendarDateLabel(date)}<small>{date.toLocaleString(locale(), { weekday: 'long' })}</small></h2>
        <CalendarEntryList {...listProps} day={date} entries={agendaEntries} taskControls={{pending,toggle}} empty={result && t('calendar.emptyDay')} />
      </aside>}
    </div>)}
    {!reminders && dialogDraft && editor(dialogDraft.draft, () => closeDialogEditor(dialogDraft))}
    {!reminders && settingsOpen && settings && <CalendarSettingsEditor settings={settings} close={() => setSettingsOpen(false)} saved={value => {
      saveSettings(value)
      setSettingsOpen(false)
    }} />}
    {deleteEntry && <ConfirmAction close={() => setDeleteEntry(undefined)} action={{
      title: t('calendar.deleteReminder'), description: t('calendar.deleteWarning', { title: deleteEntry.entry.data?.title }), label: t('calendar.deleteReminder'),
      danger: true, run: () => remove(deleteEntry),
    }} />}
  </section>
}
