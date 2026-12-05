import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ChevronLeft, ChevronRight, Plus, Search, Settings2, X } from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { calendarApi, calendarOperation, loadCalendar, type CalendarOperation } from './calendar-api'
import {
  calendarDate, calendarDateLabel, calendarEntriesByDay,
  calendarShift, calendarToday, calendarViewLabel, calendarWeekdays,
  type CalendarDate, type CalendarView,
} from './calendar-date'
import { CalendarEditor, CalendarSettingsEditor, type CalendarDraft } from './calendar-editor'
import { calendarEventQuery, reminderFilters, reminderListQuery, type ReminderFilter } from './calendar-query'
import type { CalendarSection } from './calendar-route'
import { CalendarEntryList, CalendarMonth, CalendarSidebar, CalendarTimeline, CalendarYear } from './calendar-views'
import { ConfirmAction } from './dialog'
import { useErrorReporter } from './error-provider'
import { PanelStatus, usePanel } from './panels'
import { usePreferences } from './preferences'
import { CalendarEntryKind, type CalendarEntry, type CalendarSettings } from './rpc/cloud/v1/calendar_pb'
import { defaultAccountTimezone, supportsAccountTimezone } from './timezone-options'
import { TooltipButton } from './tooltip'

const views: Record<CalendarView, string> = { day: '日', week: '周', month: '月', year: '年' }

export function CalendarNavigation({ date, today, select, section, choose }: {
  date?: string
  today?: string
  select: (date: string) => void
  section: CalendarSection
  choose: (section: CalendarSection) => void
}) {
  const { timezone } = usePreferences()
  const currentToday = today ?? calendarToday(timezone)
  return <CalendarSidebar date={calendarDate(date ?? currentToday)} today={currentToday}
    select={value => select(value.toString())} section={section} choose={choose} />
}

type CalendarPageProps = {
  date?: string
  select: (date: string) => void
  setToday: (today: string) => void
  view: CalendarView
  setView: (view: CalendarView) => void
  section: CalendarSection
}

export function CalendarPage({ date: selection, select, setToday, view, setView, section }: CalendarPageProps) {
  const report = useErrorReporter()
  const { applyTimezone, savedTimezone, timezoneReady } = usePreferences()
  const reminders = section === 'reminders'
  const kind = reminders ? CalendarEntryKind.TASK : CalendarEntryKind.EVENT
  const itemName = reminders ? '提醒事项' : '日程'
  const searchLabel = reminders ? '搜索提醒事项' : '搜索日历'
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
  useEffect(() => setToday(today), [setToday, today])

  const [draft, setDraft] = useState<CalendarDraft>()
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [deleteEntry, setDeleteEntry] = useState<CalendarEntry>()
  const [searchOpen, setSearchOpen] = useState(false)
  const [searchInput, setSearchInput] = useState('')
  const [query, setQuery] = useState('')
  const [reminderFilter, setReminderFilter] = useState<ReminderFilter>('all')
  const [pending, setPending] = useState<ReadonlySet<string>>(new Set())
  const searchField = useRef<HTMLInputElement>(null)
  const searchButton = useRef<HTMLButtonElement>(null)
  const createButton = useRef<HTMLButtonElement>(null)
  const editorTrigger = useRef<HTMLButtonElement>(null)
  const toggleOperations = useRef(new Map<string, CalendarOperation>())
  const deleteOperation = useRef<CalendarOperation>(undefined)
  const inFlight = useRef(new Set<string>())
  const readingDepth = useRef({ key: '', pages: 1 })

  const listQuery = reminders ? reminderListQuery(reminderFilter, calendarDate(today), query) : calendarEventQuery(date, view, query)
  const queryKey = JSON.stringify(listQuery) + timezone
  if (readingDepth.current.key !== queryKey) readingDepth.current = { key: queryKey, pages: 1 }
  const list = usePanel(async signal => {
    const first = await loadCalendar(listQuery, signal)
    if (!signal.aborted && first.settings) applyCalendarTimezone(first.settings)
    const entries = new Map(first.entries.map(entry => [entry.id, entry]))
    let nextCursor = first.nextCursor
    for (let page = 1; page < readingDepth.current.pages && nextCursor && !signal.aborted; page++) {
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
      if (request.signal.aborted) return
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
    const text = searchInput.trim()
    if (!text) {
      setQuery('')
      return
    }
    const timer = window.setTimeout(() => setQuery(text), 250)
    return () => window.clearTimeout(timer)
  }, [searchInput])

  useEffect(() => {
    if (searchOpen) searchField.current?.focus()
  }, [searchOpen])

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

  function closeSearch() {
    setSearchOpen(false)
    setSearchInput('')
    setQuery('')
    searchButton.current?.focus()
  }

  function submitSearch(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    setQuery(searchInput.trim())
  }

  function focusAfterAction(trigger: HTMLButtonElement | null) {
    requestAnimationFrame(() => {
      const button = trigger?.isConnected && !trigger.disabled ? trigger : createButton.current
      button?.focus({ preventScroll: true })
    })
  }

  function closeEditor() {
    setDraft(undefined)
    focusAfterAction(editorTrigger.current)
  }

  function open(entry: CalendarEntry, trigger: HTMLButtonElement) {
    editorTrigger.current = trigger
    setDraft({ entry, date: reminders ? today : date.toString(), timezone, kind })
  }

  function create() {
    editorTrigger.current = createButton.current
    setDraft({ kind, timezone, date: reminders ? today : date.toString() })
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
      await refreshList(true)
      return { ...entry, version: changed.version, completedAt: completed ? BigInt(Date.now()) : undefined }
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

  async function remove(entry: CalendarEntry) {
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

  const viewProps = { date, today, timezone, entries, open, select: selectDay, lunar }
  const listProps = { timezone, open }
  const showAgenda = !reminders && !query && view !== 'year'
  const agendaEntries = showAgenda ? calendarEntriesByDay(entries, [date], timezone).get(date.toString()) ?? [] : []
  const viewText = calendarViewLabel(date, view)
  const emptyMessage = query ? '没有匹配的' + itemName : '没有' + itemName

  return <section className="page-content calendar-workspace" data-section={section} aria-label={reminders ? '提醒事项' : '日历'}>
    <header className="calendar-toolbar">
      <h1 tabIndex={-1}>{reminders ? '提醒事项' : query ? '搜索' : viewText}</h1>
      <div className="calendar-toolbar-actions">
        <TooltipButton type="button" ref={searchButton} className="icon" label={searchLabel} aria-expanded={searchOpen} disabled={unsupportedTimezone}
          onClick={() => searchOpen ? closeSearch() : setSearchOpen(true)}><Search aria-hidden="true" /></TooltipButton>
        {!reminders && <TooltipButton type="button" className="icon" label="日历设置" disabled={!settings}
          onClick={() => setSettingsOpen(true)}><Settings2 aria-hidden="true" /></TooltipButton>}
        <button type="button" ref={createButton} className="primary calendar-create" aria-label={'新建' + itemName} aria-haspopup="dialog"
          disabled={!timezoneLoaded || unsupportedTimezone} onClick={create}><Plus aria-hidden="true" /><span>新建</span></button>
      </div>
    </header>
    {!unsupportedTimezone && searchOpen && <form className="calendar-search" onSubmit={submitSearch}>
      <Search aria-hidden="true" />
      <input ref={searchField} type="search" aria-label={'搜索' + itemName} placeholder={'搜索' + itemName} value={searchInput}
        onChange={event => setSearchInput(event.target.value)} onKeyDown={event => {
          if (event.key === 'Escape' && !event.nativeEvent.isComposing) { event.preventDefault(); closeSearch() }
        }} />
      <TooltipButton type="button" className="icon" label="关闭搜索" onClick={closeSearch}><X aria-hidden="true" /></TooltipButton>
    </form>}
    {!unsupportedTimezone && !reminders && !query && <div className="calendar-navigation">
      <div className="calendar-step">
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
    {!unsupportedTimezone && (reminders || query ? <div className="calendar-collection">
      <CalendarEntryList {...listProps} entries={entries} empty={result && emptyMessage} taskControls={reminders ? { pending, toggle } : undefined} />
      {nextCursor && <button type="button" className="chip calendar-more" disabled={moreBusy}
        onClick={() => void loadMore()}>{moreBusy ? '正在读取…' : '加载更多'}</button>}
    </div> : <div className="calendar-content" data-agenda={showAgenda || undefined} data-view={view}>
      {view === 'month' ? <CalendarMonth {...viewProps} />
        : view === 'year' ? <CalendarYear {...viewProps} select={day => { selectDay(day); setView('month') }} />
        : <CalendarTimeline {...viewProps} view={view} now={now} />}
      {showAgenda && <aside className="calendar-agenda" aria-label="当日日程">
        <h2>{calendarDateLabel(date)}<small>星期{calendarWeekdays[date.dayOfWeek - 1]}</small></h2>
        <CalendarEntryList {...listProps} day={date} entries={agendaEntries} empty={result && '这一天没有日程'} />
      </aside>}
    </div>)}
    {draft && <CalendarEditor draft={draft} close={closeEditor} refresh={() => { void refreshList(true) }} saved={async () => {
      if (draft.entry) {
        await refreshList(true)
        closeEditor()
      }
      else {
        closeEditor()
        void refreshList(true)
      }
    }} remove={setDeleteEntry} toggle={toggle} toggling={!!draft.entry && pending.has(draft.entry.id)} />}
    {settingsOpen && settings && <CalendarSettingsEditor settings={settings} close={() => setSettingsOpen(false)} saved={value => {
      applyCalendarTimezone(value)
      setSavedSettings(value)
      setSettingsOpen(false)
    }} />}
    {deleteEntry && <ConfirmAction close={() => setDeleteEntry(undefined)} action={{
      title: '删除' + itemName, description: '「' + deleteEntry.data?.title + '」将被删除。', label: '删除' + itemName,
      danger: true, run: () => remove(deleteEntry),
    }} />}
  </section>
}
