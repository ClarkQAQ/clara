import { locale, t } from '../../shared/i18n'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import type { CalendarEntry, CalendarSettings } from '../../rpc/cloud/v1/calendar_pb'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { defaultAccountTimezone, supportsAccountTimezone } from '../../shared/lib/timezone-options'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { usePanel } from '../../shared/ui/forms/panels'
import { calendarApi, loadCalendar } from './calendar-api'
import { calendarDate, calendarToday, type CalendarDate } from '../../shared/lib/calendar-date'
import type { CalendarView } from './calendar-date'
import { reminderCalendarQuery, reminderListQuery, type ReminderFilter } from './calendar-query'
import type { CalendarSection } from './calendar-route'

export const emptySearch = { input: '', query: '' }

function useCalendarSearch(section: CalendarSection) {
  const [search, setSearch] = useState<Partial<Record<CalendarSection, typeof emptySearch>>>({})
  const { input: searchInput, query } = search[section] ?? emptySearch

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

  return { searchInput, query, updateSearch, submitSearch }
}

const solarTermLabels = [
  'calendar.term.winterSolstice', 'calendar.term.minorCold', 'calendar.term.majorCold',
  'calendar.term.startOfSpring', 'calendar.term.rainWater', 'calendar.term.awakeningOfInsects',
  'calendar.term.springEquinox', 'calendar.term.pureBrightness', 'calendar.term.grainRain',
  'calendar.term.startOfSummer', 'calendar.term.grainBuds', 'calendar.term.grainInEar',
  'calendar.term.summerSolstice', 'calendar.term.minorHeat', 'calendar.term.majorHeat',
  'calendar.term.startOfAutumn', 'calendar.term.endOfHeat', 'calendar.term.whiteDew',
  'calendar.term.autumnEquinox', 'calendar.term.coldDew', 'calendar.term.frostDescent',
  'calendar.term.startOfWinter', 'calendar.term.minorSnow', 'calendar.term.majorSnow',
] as const

function useLunarLabel(showLunar: boolean) {
  const report = useErrorReporter()
  const [lunarLib, setLunarLib] = useState<typeof import('lunar-typescript')>()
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

  return showLunar && lunarLib ? (day: CalendarDate) => {
    if (day.year < 1900 || day.year > 2100) return ''
    const value = lunarLib.Solar.fromYmd(day.year, day.month, day.day).getLunar()
    const term = solarTermLabels[lunarLib.LunarUtil.JIE_QI.indexOf(value.getJieQi())]
    if (term) return t(term)
    if (value.getDay() !== 1) return locale() === 'en' ? String(value.getDay()) : value.getDayInChinese()
    if (locale() === 'zh-CN') return t('calendar.lunarMonth', { month: value.getMonthInChinese() })
    return t(value.getMonth() < 0 ? 'calendar.leapMonth' : 'calendar.lunarMonth', { month: Math.abs(value.getMonth()) })
  } : undefined
}

export function useCalendarData(section: CalendarSection, selection: string | undefined, view: CalendarView) {
  const report = useErrorReporter()
  const { applyTimezone, savedTimezone, timezoneReady } = usePreferences()
  const reminders = section === 'reminders'
  const search = useCalendarSearch(section)
  const { query } = search
  const [reminderFilter, setReminderFilter] = useState<ReminderFilter>('all')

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

  const lunar = useLunarLabel(!reminders && settings?.showLunar === true)
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 30_000)
    return () => window.clearInterval(timer)
  }, [])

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

  function saveSettings(value: CalendarSettings) {
    applyCalendarTimezone(value)
    setSavedSettings(value)
  }

  return {
    settingsPanel, settings, saveSettings, requestedTimezone, timezoneLoaded, unsupportedTimezone, timezone,
    now, today, date, lunar, search, reminderFilter, setReminderFilter, list, result, entries, nextCursor, moreBusy, loadMore,
  }
}
