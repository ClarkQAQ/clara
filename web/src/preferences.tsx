import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { create, fromJson, toJson } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from './api'
import { DisplayError, errorMessage as message } from './errors'
import { defaultAccountTimezone, supportsAccountTimezone } from './timezone-options'
import type { ConversationWorkspaceSidebarSettings } from './rpc/cloud/v1/conversations_pb'
import {
  ComposerSettingsSchema,
  type ComposerSettings,
  AppearanceProfileSchema,
  AppearanceSettingsSchema,
  SidebarSettingsSchema,
  type AppearanceProfile,
  type AppearanceSettings,
  type Preferences as AccountPreferences,
  type SidebarSettings,
} from './rpc/cloud/v1/preferences_pb'

export const accents: Record<string, string> = {
  gray: '#73798b',
  blue: '#1876ab',
  yellow: '#a36e13',
  pink: '#9d527a',
  lime: '#577518',
  purple: '#7760ad',
}
export const defaultProfile = () =>
  create(AppearanceProfileSchema, {
    preset: 'clara',
    accent: 'pink',
    interfaceSize: 14,
    contentSize: 15,
    codeSize: 12,
    contrast: 60,
  })
export const defaultAppearance = () =>
  create(AppearanceSettingsSchema, {
    mode: 'dark',
    shared: defaultProfile(),
    light: defaultProfile(),
    dark: defaultProfile(),
    reducedMotion: 'system',
    diffStyle: 'color',
  })
export const defaultComposer = () => create(ComposerSettingsSchema, {followupMode: "steer"})
export const defaultSidebar = () =>
  create(SidebarSettingsSchema, {
    sort: 'updated',
    showPinned: true,
    showGroups: true,
    showEmptyGroups: true,
  })
export const hexColor = /^#[a-f\d]{6}$/i
export function validAppearance(a: AppearanceSettings) {
  return (
    ['system', 'light', 'dark'].includes(a.mode) &&
    ['system', 'on', 'off'].includes(a.reducedMotion) &&
    ['color', 'sign'].includes(a.diffStyle) &&
    [a.shared, a.light, a.dark].every(
      (p) =>
        p &&
        ['clara', 'neutral', 'paper'].includes(p.preset) &&
        (Object.hasOwn(accents, p.accent) || hexColor.test(p.accent)) &&
        [p.lightBackground, p.lightForeground, p.darkBackground, p.darkForeground].every(
          (c) => !c || hexColor.test(c),
        ) &&
        Number.isInteger(p.interfaceSize) &&
        p.interfaceSize >= 12 &&
        p.interfaceSize <= 20 &&
        Number.isInteger(p.contentSize) &&
        p.contentSize >= 12 &&
        p.contentSize <= 24 &&
        Number.isInteger(p.codeSize) &&
        p.codeSize >= 10 &&
        p.codeSize <= 20 &&
        Number.isInteger(p.contrast) &&
        p.contrast >= 0 &&
        p.contrast <= 100,
    )
  )
}
export function parseAppearance(value: unknown) {
  const a = fromJson(
    AppearanceSettingsSchema,
    value as Parameters<typeof fromJson<typeof AppearanceSettingsSchema>>[1],
  )
  if (!validAppearance(a)) throw new DisplayError('外观配置包含无效的颜色、字号或选项')
  return a
}
export function resolvedMode(
  a: AppearanceSettings,
  systemLight = matchMedia('(prefers-color-scheme: light)').matches,
): 'light' | 'dark' {
  return a.mode === 'light' || (a.mode === 'system' && systemLight) ? 'light' : 'dark'
}
export function activeProfile(a: AppearanceSettings, mode = resolvedMode(a)) {
  return (a.separateModes ? a[mode] : a.shared) ?? defaultProfile()
}
export function profileColors(p: AppearanceProfile, mode: 'light' | 'dark') {
  const light = mode === 'light'
  const background = light ? p.lightBackground : p.darkBackground
  const foreground = light ? p.lightForeground : p.darkForeground
  return {
    background:
      background ||
      (p.preset === 'paper'
        ? light
          ? '#f7f3e8'
          : '#171510'
        : p.preset === 'neutral'
          ? light
            ? '#fafafa'
            : '#171717'
          : light
            ? '#ffffff'
            : '#0e0e0e'),
    foreground:
      foreground || (p.preset === 'paper' ? (light ? '#302d26' : '#e7e0d1') : light ? '#202020' : '#ededed'),
  }
}
export function applyAppearance(a: AppearanceSettings) {
  const mode = resolvedMode(a)
  const p = activeProfile(a, mode)
  const colors = profileColors(p, mode)
  const root = document.documentElement
  root.dataset.theme = a.mode
  root.dataset.resolvedTheme = mode
  root.dataset.accent = p.accent
  root.dataset.diffStyle = a.diffStyle
  root.dataset.fullWidth = String(a.fullWidth)
  const reduced =
    a.reducedMotion === 'on' ||
    (a.reducedMotion === 'system' && matchMedia('(prefers-reduced-motion: reduce)').matches)
  root.dataset.reducedMotion = String(reduced)
  const mix = (amount: number) => `color-mix(in srgb, ${colors.foreground} ${amount}%, ${colors.background})`
  const chrome = mode === 'light'
    ? mix(4)
    : p.preset === 'clara' && !p.darkBackground
      ? '#000'
      : `color-mix(in srgb, #000 65%, ${colors.background})`
  const variables: Record<string, string> = {
    '--foreground': colors.foreground,
    '--base': colors.background,
    '--accent': accents[p.accent] ?? p.accent,
    '--chrome': chrome,
    '--panel': mix(4.7 + p.contrast * 0.05),
    '--raised': mix(4.4 + p.contrast * 0.1),
    '--control': mix(8 + p.contrast * 0.1),
    '--hover': mix(6 + p.contrast * 0.1),
    '--text-secondary': mix(76 + p.contrast * 0.15),
    '--muted': mix(57 + p.contrast * 0.25),
    '--line': mix(7.8 + p.contrast * 0.12),
    '--edge': mix(12 + p.contrast * 0.15),
    '--interface-size': p.interfaceSize + 'px',
    '--content-size': p.contentSize + 'px',
    '--code-size': p.codeSize + 'px',
  }
  for (const [key, value] of Object.entries(variables)) root.style.setProperty(key, value)
  root.style.colorScheme = mode
  return reduced
}

function cachedAppearance(account: string) {
  try {
    const raw = localStorage.getItem('clara.appearance.' + account)
    if (raw) return parseAppearance(JSON.parse(raw))
  } catch {
    /* Ignore an obsolete or unavailable cache. */
  }
  const a = defaultAppearance()
  try {
    const legacyOwner = localStorage.getItem('clara.appearance-legacy-owner')
    if (legacyOwner && legacyOwner !== account) return a
    const mode = localStorage.getItem('clara.theme')
    const accent = localStorage.getItem('clara.accent')
    if (mode && ['system', 'dark', 'light'].includes(mode)) a.mode = mode
    if (accent && Object.hasOwn(accents, accent)) a.shared!.accent = accent
    if (mode || accent) localStorage.setItem('clara.appearance-legacy-owner', account)
  } catch {
    /* Defaults remain usable without storage. */
  }
  return a
}

type ComposerChanges = Partial<Pick<ComposerSettings,
  'followupMode' | 'showContextUsage' | 'defaultPlanMode' | 'disablePlanModeOnApproval' | 'showUltraMode' | 'showPersistentMode'>>
type TimezonePreference = Pick<AccountPreferences, 'timezone' | 'timezoneVersion'>

type Preferences = {
  timezone: string
  savedTimezone: string
  timezoneReady: boolean
  timezoneSaving: boolean
  applyTimezone: (value: TimezonePreference) => void
  setTimezone: (timezone: string) => Promise<void>
  composer: ComposerSettings
  setComposer: (changes: ComposerChanges) => Promise<void>
  composerSaving: boolean
  deleteConversationFiles: boolean
  setDeleteConversationFiles: (checked: boolean) => void
  appearance: AppearanceSettings
  sidebar: SidebarSettings
  reducedMotion: boolean
  mode: 'light' | 'dark'
  ready: boolean
  setAppearance: (a: AppearanceSettings) => void
  setSidebar: (s: SidebarSettings) => Promise<void>
}
const PreferencesContext = createContext<Preferences>({
  timezone: defaultAccountTimezone,
  savedTimezone: defaultAccountTimezone,
  timezoneReady: false,
  timezoneSaving: false,
  applyTimezone: () => {},
  setTimezone: async () => {},
  composer: defaultComposer(),
  setComposer: async () => {},
  composerSaving: false,
  deleteConversationFiles: false,
  setDeleteConversationFiles: () => {},
  appearance: defaultAppearance(),
  sidebar: defaultSidebar(),
  reducedMotion: false,
  mode: 'dark',
  ready: false,
  setAppearance: () => {},
  setSidebar: async () => {},
})
export const usePreferences = () => useContext(PreferencesContext)

export function PreferencesProvider({ account, workspaceSidebar, children }: {
  account: string; workspaceSidebar?: ConversationWorkspaceSidebarSettings; children: ReactNode
}) {
  const [savedTimezone, setSavedTimezone] = useState<string>()
  const timezone = useMemo(() => savedTimezone && supportsAccountTimezone(savedTimezone)
    ? savedTimezone : defaultAccountTimezone, [savedTimezone])
  const [timezoneSaving, setTimezoneSaving] = useState(false)
  const timezonePreference = useRef<TimezonePreference>(undefined)
  const timezoneWriting = useRef(false)
  const timezoneConflict = useRef(false)
  const [appearance, setAppearanceState] = useState(() => cachedAppearance(account))
  const [composer, setComposerState] = useState(defaultComposer)
  const [composerSaving, setComposerSaving] = useState(false)
  const [deleteConversationFiles, setDeleteConversationFilesState] = useState(false)
  const deletionPreferenceRevision = useRef(0)
  const composerVersion = useRef(0n)
  const composerWriting = useRef(false)
  const [sidebar, setSidebarState] = useState(defaultSidebar)
  const [ready, setReady] = useState(false)
  const [systemTick, setSystemTick] = useState(0)
  const [loadIssue, setLoadIssue] = useState('')
  const [appearanceIssue, setAppearanceIssue] = useState('')
  const [sidebarIssue, setSidebarIssue] = useState('')
  const issue = [loadIssue, appearanceIssue, sidebarIssue].filter(Boolean).join('；')
  const [saving, setSaving] = useState(false)
  const latest = useRef(appearance)
  const versions = useRef({ appearance: 0n, sidebar: 0n })
  const dirty = useRef(false)
  const writing = useRef(false)
  const sidebarWriting = useRef(false)
  const pendingSidebar = useRef<SidebarSettings>(undefined)
  const request = useRef(0)
  const alive = useRef(true)
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const mode = resolvedMode(appearance)
  const reducedMotion =
    appearance.reducedMotion === 'on' ||
    (appearance.reducedMotion === 'system' && matchMedia('(prefers-reduced-motion: reduce)').matches)
  const pendingKey = 'clara.appearance-pending.' + account
  const rememberPending = () => {
    try {
      localStorage.setItem(
        pendingKey,
        JSON.stringify({
          version: String(versions.current.appearance),
          appearance: toJson(AppearanceSettingsSchema, latest.current),
        }),
      )
    } catch {}
  }
  const forgetPending = () => {
    try {
      localStorage.removeItem(pendingKey)
    } catch {}
  }
  const cache = (a: AppearanceSettings) => {
    try {
      localStorage.setItem('clara.appearance.' + account, JSON.stringify(toJson(AppearanceSettingsSchema, a)))
    } catch {
      /* The server remains authoritative. */
    }
  }

  function applySidebar(value: SidebarSettings | undefined, version: bigint) {
    if (version < versions.current.sidebar) return
    versions.current.sidebar = version
    setSidebarState(value ?? defaultSidebar())
  }

  const applyTimezone = useCallback((value: TimezonePreference) => {
    if (!alive.current) return
    const saved = value.timezone || defaultAccountTimezone
    if (timezonePreference.current && value.timezoneVersion < timezonePreference.current.timezoneVersion) return
    timezonePreference.current = { timezone: saved, timezoneVersion: value.timezoneVersion }
    timezoneConflict.current = false
    setSavedTimezone(saved)
  }, [])

  async function refreshTimezone() {
    const result = await api.getPreferences({})
    if (alive.current && result.preferences) applyTimezone(result.preferences)
  }

  async function setTimezone(value: string) {
    if (timezoneWriting.current) return
    timezoneWriting.current = true
    setTimezoneSaving(true)
    try {
      if (timezoneConflict.current) await refreshTimezone()
      if (!alive.current) return
      const current = timezonePreference.current
      if (!current) throw new DisplayError('无法读取已保存的时区。')
      if (current.timezone === value) return
      const result = await api.updateTimezone({ timezone: value, version: current.timezoneVersion })
      if (alive.current && result.preferences) applyTimezone(result.preferences)
    } catch (reason) {
      if (ConnectError.from(reason).code !== Code.Aborted) throw reason
      timezoneConflict.current = true
      try { await refreshTimezone() } catch {}
      if (timezonePreference.current?.timezone !== value) throw new DisplayError('账号设置已更新，时区尚未保存。')
    } finally {
      timezoneWriting.current = false
      if (alive.current) setTimezoneSaving(false)
    }
  }

  function setDeleteConversationFiles(checked: boolean) {
    deletionPreferenceRevision.current++
    setDeleteConversationFilesState(checked)
  }

  useLayoutEffect(() => {
    if (workspaceSidebar) applySidebar(workspaceSidebar.settings, workspaceSidebar.version)
  }, [workspaceSidebar])

  async function refresh() {
    const refreshOther = !composerWriting.current && !writing.current && !dirty.current &&
      !sidebarWriting.current && !pendingSidebar.current
    const generation = refreshOther ? ++request.current : request.current
    const deletionRevision = deletionPreferenceRevision.current
    try {
      const value = await api.getPreferences({}).then((result) => result.preferences!)
      if (!alive.current) return
      applyTimezone(value)
      if (
        !refreshOther ||
        generation !== request.current ||
        dirty.current ||
        writing.current ||
        sidebarWriting.current || composerWriting.current
      )
        return
      versions.current.appearance = value.appearanceVersion
      let pending: { version: string; appearance: unknown } | undefined
      try {
        pending = JSON.parse(localStorage.getItem(pendingKey) ?? 'null') ?? undefined
      } catch {}
      let pendingAppearance: AppearanceSettings | undefined
      if (pending && pending.version === String(value.appearanceVersion)) {
        try {
          pendingAppearance = parseAppearance(pending.appearance)
        } catch {
          forgetPending()
          pending = undefined
        }
      }
      if (pendingAppearance) {
        latest.current = pendingAppearance
        setAppearanceState(latest.current)
        dirty.current = true
      } else if (value.appearance) {
        latest.current = value.appearance
        setAppearanceState(value.appearance)
        cache(value.appearance)
      } else dirty.current = true
      setComposerState(value.composer ?? defaultComposer())
      if (deletionRevision === deletionPreferenceRevision.current) {
        setDeleteConversationFilesState(value.deleteConversationFiles)
      }
      composerVersion.current = value.composerVersion
      applySidebar(value.sidebar, value.sidebarVersion)
      setReady(true)
      setLoadIssue('')
      setAppearanceIssue('')
      setSidebarIssue('')
      if (pending && !dirty.current) {
        forgetPending()
        setAppearanceIssue('外观已在其他设备更新，已读取最新配置，请重新修改。')
      }
      if (dirty.current) void save()
    } catch (reason) {
      if (alive.current && (refreshOther || !timezonePreference.current)) setLoadIssue('未能读取账号设置：' + message(reason))
    }
  }
  async function save() {
    if (writing.current || !dirty.current) return
    writing.current = true
    setSaving(true)
    const value = latest.current
    try {
      const result = await api
        .updateAppearance({ appearance: value, version: versions.current.appearance })
        .then((result) => result.preferences!)
      if (!alive.current) return
      versions.current.appearance = result.appearanceVersion
      dirty.current = latest.current !== value
      cache(latest.current)
      if (dirty.current) rememberPending()
      else forgetPending()
      setAppearanceIssue('')
    } catch (reason) {
      if (!alive.current) return
      if (ConnectError.from(reason).code === Code.Aborted) {
        let result
        try {
          result = await api.getPreferences({}).then((result) => result.preferences!)
        } catch {
          setAppearanceIssue('读取最新外观失败，请重试。')
          return
        }
        if (!alive.current) return
        versions.current.appearance = result.appearanceVersion
        if (result.appearance) {
          latest.current = result.appearance
          setAppearanceState(result.appearance)
          cache(result.appearance)
        }
        dirty.current = false
        forgetPending()
        setAppearanceIssue('外观已在其他设备更新，已读取最新配置，请重新修改。')
      } else setAppearanceIssue('外观尚未同步：' + message(reason))
      return
    } finally {
      writing.current = false
      if (alive.current) setSaving(false)
    }
    if (dirty.current && alive.current) void save()
  }
  function setAppearance(value: AppearanceSettings) {
    if (!validAppearance(value)) return
    latest.current = value
    dirty.current = true
    request.current++
    setAppearanceState(value)
    cache(value)
    rememberPending()
    clearTimeout(timer.current)
    timer.current = setTimeout(() => void save(), 350)
  }
  async function setSidebar(value: SidebarSettings) {
    if (sidebarWriting.current) throw new DisplayError('正在保存侧栏设置，请稍候')
    sidebarWriting.current = true
    request.current++
    pendingSidebar.current = value
    try {
      const result = await api
        .updateSidebarSettings({ sidebar: value, version: versions.current.sidebar })
        .then((result) => result.preferences!)
      if (!alive.current) return
      applySidebar(result.sidebar ?? value, result.sidebarVersion)
      pendingSidebar.current = undefined
      setSidebarIssue('')
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted) {
        const result = await api.getPreferences({}).then((result) => result.preferences!)
        if (!alive.current) return
        applySidebar(result.sidebar, result.sidebarVersion)
        pendingSidebar.current = undefined
      }
      if (alive.current) setSidebarIssue('侧栏设置未保存：' + message(reason))
      throw reason
    } finally {
      sidebarWriting.current = false
    }
  }
  async function setComposer(changes: ComposerChanges) {
    if (composerWriting.current) return
    const value = create(ComposerSettingsSchema, {...composer, ...changes})
    composerWriting.current = true
    setComposerSaving(true)
    request.current++
    try {
      const result = await api.updateComposerSettings({composer: value, version:composerVersion.current})
      if (!alive.current) return
      composerVersion.current = result.preferences!.composerVersion
      setComposerState(result.preferences!.composer ?? defaultComposer())
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted) {
        const result = await api.getPreferences({})
        if (alive.current) {
          composerVersion.current = result.preferences!.composerVersion
          setComposerState(result.preferences!.composer ?? defaultComposer())
        }
      }
      throw reason
    } finally {
      composerWriting.current = false
      if (alive.current) setComposerSaving(false)
    }
  }
  useLayoutEffect(() => {
    applyAppearance(appearance)
  }, [appearance, systemTick])
  useEffect(() => {
    alive.current = true
    void refresh()
    let last = 0
    const visible = () => {
      if (document.hidden || Date.now() - last < 1000) return
      last = Date.now()
      void refresh()
    }
    const system = () => setSystemTick((value) => value + 1)
    const media = [
      matchMedia('(prefers-color-scheme: light)'),
      matchMedia('(prefers-reduced-motion: reduce)'),
    ]
    media.forEach((m) => m.addEventListener('change', system))
    document.addEventListener('visibilitychange', visible)
    window.addEventListener('focus', visible)
    return () => {
      alive.current = false
      request.current++
      clearTimeout(timer.current)
      document.removeEventListener('visibilitychange', visible)
      window.removeEventListener('focus', visible)
      media.forEach((m) => m.removeEventListener('change', system))
    }
  }, [account])
  return (
    <PreferencesContext.Provider
      value={{ timezone, savedTimezone: savedTimezone ?? defaultAccountTimezone, timezoneReady: !!savedTimezone,
        timezoneSaving, applyTimezone, setTimezone, appearance, sidebar, composer, composerSaving, deleteConversationFiles, setDeleteConversationFiles,
        reducedMotion, mode, ready, setAppearance, setSidebar, setComposer }}
    >
      {children}
      {(issue || saving) && (
        <div className="preference-status" role={issue ? 'alert' : 'status'}>
          {issue || '正在同步外观…'}
          {issue && (
            <button
              onClick={() => {
                if (pendingSidebar.current) void setSidebar(pendingSidebar.current).catch(() => {})
                else if (dirty.current) void save()
                else void refresh()
              }}
            >
              重试
            </button>
          )}
        </div>
      )}
    </PreferencesContext.Provider>
  )
}
