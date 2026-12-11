import { useEffect, useLayoutEffect, useRef, useState, type FormEvent } from 'react'
import { ChevronLeft, ChevronRight, Settings2 } from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { calendarApi, calendarOperation, loadCalendar, type CalendarOperation } from './calendar-api'
import {
  calendarDate, calendarDateLabel, calendarEntriesByDay,
  calendarShift, calendarToday, calendarViewLabel, calendarWeekdays,
  type CalendarDate, type CalendarView,
} from './calendar-date'
import { CalendarEditor, CalendarSettingsEditor, type CalendarDraft, type InlineCalendarEditor } from './calendar-editor'
import { reminderCalendarQuery, reminderFilters, reminderListQuery, type ReminderFilter } from './calendar-query'
import type { CalendarSection } from './calendar-route'
import { CalendarEntryList, CalendarMonth, CalendarTimeline, CalendarYear } from './calendar-views'
import { ConfirmAction } from './dialog'
import { useErrorReporter } from './error-provider'
import { PanelStatus, usePanel } from './panels'
import { usePreferences } from './preferences'
import type { CalendarEntry, CalendarSettings } from './rpc/cloud/v1/calendar_pb'
import { defaultAccountTimezone, supportsAccountTimezone } from './timezone-options'
import { TooltipButton } from './tooltip'
import { WorkspaceCreateButton, WorkspacePageHeader, WorkspacePageSearch } from './workspace-page'

const views: Record<CalendarView, string> = { day: '日', week: '周', month: '月', year: '年' }
const emptySearch = { input: '', query: '' }

type InlineDraft = { draft: CalendarDraft; index: number; saving?: boolean; completion?: InlineCalendarEditor['completion'] }
type InlineEditors = { active?: string; drafts: ReadonlyMap<string, InlineDraft>; focus?: { id?: string } }
type DialogDraft = { draft: CalendarDraft; trigger: HTMLButtonElement | null }
type DeleteEntry = { entry: CalendarEntry; closeEditor: () => void }

type CalendarPageProps = {
  date?: string
  select: (date: string) => void
  view: CalendarView
  setView: (view: CalendarView) => void
  section: CalendarSection
  choose: (section: CalendarSection) => void
}

export function CalendarPage({ date: selection, select, view, setView, section, choose }: CalendarPageProps) {
  const report = useErrorReporter()
  const { applyTimezone, savedTimezone, timezoneReady } = usePreferences()
  const reminders = section === 'reminders'
  const itemName = '提醒事项'
  const searchLabel = '搜索提醒事项'
  function applyCalendarTimezone(value: CalendarSettings) {
    applyTimezone({ timezone: value.timezone, timezoneVersion: value.version })
  }
  const settingsPanel = usePanel(async signal => {
    const value = await calendarApi.getCalendarSettings({}, { signal })
    if (!signal.aborted) applyCalendarTimezone(value)
    return value
  })
  const [savedSettings, setSavedSettings] = useState<CalendarSettings>()
  const settings = settingsPanel.data && settingsPanel.data.version >= (savedSettings?.version ?? 0n) ? settingsPanel.data : savedSettings
  const requestedTimezone = timezoneReady ? savedTimezone : settings?.timezone ?? defaultAccountTimezone
  const timezoneLoaded = timezoneReady || !!settings
  const unsupportedTimezone = !supportsAccountTimezone(requestedTimezone)
  const timezone = unsupportedTimezone ? defaultAccountTimezone : requestedTimezone
  const [now, setNow] = useState(Date.now)
  const today = (unsupportedTimezone && settings?.today) || calendarToday(timezone)
  const date = calendarDate(selection ?? today)

  const [lunarLib, setLunarLib] = useState<typeof import('lunar-typescript')>()
  const showLunar = !reminders && settings?.showLunar === true
  useEffect(() => {
    if (!showLunar || lunarLib) return
    let active = true
    void import('lunar-typescript').then(module => {
      if (active) setLunarLib(module)
    }).catch(reason => {
      if (active) report(reason)
    })
    return () => { active = false }
  }, [lunarLib, report, showLunar])

  const lunar = showLunar && lunarLib ? (day: CalendarDate) => {
    if (day.year < 1900 || day.year > 2100) return ''
    const value = lunarLib.Solar.fromYmd(day.year, day.month, day.day).getLunar()
    return value.getJieQi() || (value.getDay() === 1 ? value.getMonthInChinese() + '月' : value.getDayInChinese())
  } : undefined

  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 30_000)
    return () => window.clearInterval(timer)
  }, [])

  const [inline, setInline] = useState<InlineEditors>(() => ({ drafts: new Map() }))
  const [dialogDraft, setDialogDraft] = useState<DialogDraft>()
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [deleteEntry, setDeleteEntry] = useState<DeleteEntry>()
  const [search, setSearch] = useState<Partial<Record<CalendarSection, typeof emptySearch>>>({})
  const { input: searchInput, query } = search[section] ?? emptySearch
  const [reminderFilter, setReminderFilter] = useState<ReminderFilter>('all')
  const [pending, setPending] = useState<ReadonlySet<string>>(new Set())
  const createButton = useRef<HTMLButtonElement>(null)
  const reminderCollection = useRef<HTMLDivElement>(null)
  const toggleOperations = useRef(new Map<string, CalendarOperation>())
  const deleteOperation = useRef<CalendarOperation>(undefined)
  const inFlight = useRef(new Set<string>())
  const readingDepth = useRef({ key: '', pages: 1 })

  const listQuery = reminders ? reminderListQuery(reminderFilter, calendarDate(today), query) : reminderCalendarQuery(date, view, query)
  const queryKey = section + ':' + JSON.stringify(listQuery) + timezone
  if (readingDepth.current.key !== queryKey) readingDepth.current = { key: queryKey, pages: 1 }
  const list = usePanel(async signal => {
    const first = await loadCalendar(listQuery, signal)
    if (!signal.aborted && first.settings) applyCalendarTimezone(first.settings)
    const entries = new Map(first.entries.map(entry => [entry.id, entry]))
    let nextCursor = first.nextCursor
    for (let page = 1; (!reminders && !query || page < readingDepth.current.pages) && nextCursor && !signal.aborted; page++) {
      const next = await loadCalendar(listQuery, signal, nextCursor)
      for (const entry of next.entries) entries.set(entry.id, entry)
      nextCursor = next.nextCursor
    }
    return { key: queryKey, value: { ...first, entries: [...entries.values()], nextCursor } }
  }, queryKey)
  const result = timezoneLoaded && !unsupportedTimezone && list.data?.key === queryKey ? list.data.value : undefined
  const [more, setMore] = useState<{ result: typeof result; entries: CalendarEntry[]; cursor: string }>()
  const [moreBusy, setMoreBusy] = useState(false)
  const moreRequest = useRef<AbortController>(undefined)
  const loadedMore = more?.result === result ? more : undefined
  const entries = loadedMore ? [...(result?.entries ?? []), ...loadedMore.entries] : result?.entries ?? []
  const nextCursor = loadedMore?.cursor ?? result?.nextCursor

  useEffect(() => {
    moreRequest.current?.abort()
    moreRequest.current = undefined
    setMoreBusy(false)
    return () => moreRequest.current?.abort()
  }, [queryKey, result])

  async function loadMore() {
    if (!nextCursor || moreRequest.current) return
    const request = new AbortController()
    moreRequest.current = request
    setMoreBusy(true)
    try {
      const page = await loadCalendar(listQuery, request.signal, nextCursor)
      if (request.signal.aborted || readingDepth.current.key !== queryKey) return
      const ids = new Set(entries.map(entry => entry.id))
      setMore({ result, entries: [...(loadedMore?.entries ?? []), ...page.entries.filter(entry => !ids.has(entry.id))], cursor: page.nextCursor })
      readingDepth.current.pages++
    } catch (reason) {
      if (!request.signal.aborted) report(reason)
    } finally {
      if (moreRequest.current === request) {
        moreRequest.current = undefined
        setMoreBusy(false)
      }
    }
  }

  useEffect(() => {
    if (!reminders) return
    setDialogDraft(undefined)
    setSettingsOpen(false)
  }, [reminders])

  const refreshList = list.refresh
  const refreshSettings = settingsPanel.refresh
  useEffect(() => {
    let last = 0
    function refresh() {
      if (document.visibilityState !== 'visible' || Date.now() - last < 1000) return
      last = Date.now()
      setNow(last)
      void refreshSettings(true)
      void refreshList(true)
    }
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', refresh)
    const timer = window.setInterval(() => {
      if (readingDepth.current.pages === 1 && !moreRequest.current) refresh()
    }, 15_000)
    return () => {
      window.removeEventListener('focus', refresh)
      document.removeEventListener('visibilitychange', refresh)
      window.clearInterval(timer)
    }
  }, [refreshList, refreshSettings])

  function updateSearch(patch: Partial<typeof emptySearch>) {
    setSearch(previous => ({ ...previous, [section]: { ...(previous[section] ?? emptySearch), ...patch } }))
  }

  useEffect(() => {
    const text = searchInput.trim()
    if (text === query) return
    const timer = window.setTimeout(() => updateSearch({ query: text }), 250)
    return () => window.clearTimeout(timer)
  }, [section, searchInput, query])

  function submitSearch(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    updateSearch({ query: searchInput.trim() })
  }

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
      if (trigger && changed.version === entry.version + 1n) {
        setInline(current => {
          const state = current.drafts.get(id)
          if (!state) return current
          const completion = { from: entry.version, entry: updated }
          return { ...current, drafts: new Map(current.drafts).set(id, { ...state, completion }) }
        })
      }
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

  function selectDay(day: CalendarDate) {
    select(day.toString())
  }

  function editor(draft: CalendarDraft, close: (id?: string) => void, inlineEditor?: InlineCalendarEditor) {
    return <CalendarEditor draft={draft} inline={inlineEditor}
      close={() => close(draft.entry?.id)} refresh={() => { void refreshList(true) }} saved={async id => {
        await refreshList(true)
        close(id)
      }} remove={entry => setDeleteEntry({ entry, closeEditor: () => close() })} toggle={toggle}
      toggling={!!draft.entry && pending.has(draft.entry.id)} />
  }

  const viewProps = { date, today, timezone, entries, open, select: selectDay, lunar }
  const listProps = { timezone, open }
  const showAgenda = !reminders && !query && view !== 'year'
  const agendaEntries = showAgenda ? calendarEntriesByDay(entries, [date], timezone).get(date.toString()) ?? [] : []
  const viewText = calendarViewLabel(date, view)
  const emptyMessage = query ? '没有匹配的' + itemName : '没有' + itemName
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

  return <section className="workspace-page calendar-workspace" data-section={section} aria-label="提醒事项">
    <WorkspacePageHeader heading={<h1>提醒事项</h1>} actions={<>
      {!reminders && <TooltipButton type="button" className="icon" label="日历设置" disabled={!settings}
        onClick={() => setSettingsOpen(true)}><Settings2 aria-hidden="true" /></TooltipButton>}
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
      <WorkspaceCreateButton ref={createButton} aria-label={'添加' + itemName} aria-haspopup={reminders ? undefined : 'dialog'}
        disabled={!timezoneLoaded || unsupportedTimezone} onClick={create}>添加</WorkspaceCreateButton>
    </>} />
    <div className="calendar-segment reminder-views" role="group" aria-label="提醒事项视图">
      <button type="button" aria-pressed={reminders} onClick={() => choose('reminders')}>列表</button>
      <button type="button" aria-pressed={!reminders} onClick={() => choose('calendar')}>日历</button>
    </div>
    {!unsupportedTimezone && !reminders && !query && <div className="calendar-navigation">
      <div className="calendar-step"><strong>{viewText}</strong>
        <TooltipButton type="button" className="icon" label={'上一' + views[view]} onClick={() => selectDay(calendarShift(date, view, -1))}>
          <ChevronLeft aria-hidden="true" />
        </TooltipButton>
        <button className="chip" type="button" onClick={() => select(today)}>今天</button>
        <TooltipButton type="button" className="icon" label={'下一' + views[view]} onClick={() => selectDay(calendarShift(date, view, 1))}>
          <ChevronRight aria-hidden="true" />
        </TooltipButton>
      </div>
      <div className="calendar-segment" role="group" aria-label="日历视图">
        {(Object.keys(views) as CalendarView[]).map(key => <button type="button" aria-pressed={view === key} key={key}
          onClick={() => setView(key)}>{views[key]}</button>)}
      </div>
    </div>}
    {!unsupportedTimezone && reminders && <div className="calendar-navigation">
      <div className="calendar-segment reminder-filters" role="group" aria-label="筛选提醒事项">
        {(Object.keys(reminderFilters) as ReminderFilter[]).map(key => <button key={key} type="button" aria-pressed={reminderFilter === key}
          onClick={() => setReminderFilter(key)}>{reminderFilters[key]}</button>)}
      </div>
    </div>}
    <div className="calendar-status">{unsupportedTimezone
      ? <p className="error" role="alert">此浏览器无法显示时区 {requestedTimezone}，请在常规设置中选择其他时区。</p>
      : <PanelStatus busy={list.busy || (!result && !list.error)}
        error={list.error || settingsPanel.error} refresh={() => { void refreshList(); void refreshSettings() }} />}</div>
    <div ref={reminderCollection} className="calendar-collection" hidden={!reminders || unsupportedTimezone}>
      <CalendarEntryList {...listProps} entries={reminders ? entries : []} empty={reminders && result ? emptyMessage : undefined}
        taskControls={{ pending, toggle }} inline={{ active: inline.active, drafts: new Map(inlineRows) }} />
      {reminders && nextCursor && <button type="button" className="chip calendar-more" disabled={moreBusy}
        onClick={() => void loadMore()}>{moreBusy ? '正在读取…' : '加载更多'}</button>}
    </div>
    {!unsupportedTimezone && !reminders && (query ? <div className="calendar-collection">
      <CalendarEntryList {...listProps} entries={entries} empty={result && emptyMessage} taskControls={{ pending, toggle }} />
      {nextCursor && <button type="button" className="chip calendar-more" disabled={moreBusy}
        onClick={() => void loadMore()}>{moreBusy ? '正在读取…' : '加载更多'}</button>}
    </div> : <div className="calendar-content" data-agenda={showAgenda || undefined} data-view={view}>
      {view === 'month' ? <CalendarMonth {...viewProps} />
        : view === 'year' ? <CalendarYear {...viewProps} select={day => { selectDay(day); setView('month') }} />
        : <CalendarTimeline {...viewProps} view={view} now={now} />}
      {showAgenda && <aside className="calendar-agenda" aria-label="当日提醒">
        <h2>{calendarDateLabel(date)}<small>星期{calendarWeekdays[date.dayOfWeek - 1]}</small></h2>
        <CalendarEntryList {...listProps} day={date} entries={agendaEntries} taskControls={{pending,toggle}} empty={result && '当天没有提醒事项'} />
      </aside>}
    </div>)}
    {!reminders && dialogDraft && editor(dialogDraft.draft, () => closeDialogEditor(dialogDraft))}
    {!reminders && settingsOpen && settings && <CalendarSettingsEditor settings={settings} close={() => setSettingsOpen(false)} saved={value => {
      applyCalendarTimezone(value)
      setSavedSettings(value)
      setSettingsOpen(false)
    }} />}
    {deleteEntry && <ConfirmAction close={() => setDeleteEntry(undefined)} action={{
      title: '删除' + itemName, description: '「' + deleteEntry.entry.data?.title + '」将被删除。', label: '删除' + itemName,
      danger: true, run: () => remove(deleteEntry),
    }} />}
  </section>
}
