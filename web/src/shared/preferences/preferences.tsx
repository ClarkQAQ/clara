import { useErrorMessage } from '../errors/use-error-message'
import { t } from '../i18n'
import { useLocalePreference } from './locale-preference'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { create, toJson } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from '../api/api'
import { DisplayError, errorMessage as message } from '../errors/errors'
import { defaultAccountTimezone, supportsAccountTimezone } from '../lib/timezone-options'
import type { ConversationWorkspaceSidebarSettings } from '../../rpc/cloud/v1/conversations_pb'
import { ComposerSettingsSchema, AppearanceSettingsSchema, type AppearanceSettings, type SidebarSettings } from '../../rpc/cloud/v1/preferences_pb'
import { type TimezonePreference, defaultComposer, defaultSidebar, type ComposerChanges, PreferencesContext } from './preferences-context'
import { cachedAppearance, resolvedMode, parseAppearance, validAppearance, applyAppearance } from './appearance'

export function PreferencesProvider({ account, workspaceSidebar, children }: {
  account: string; workspaceSidebar?: ConversationWorkspaceSidebarSettings; children: ReactNode
}) {
  const language = useLocalePreference(account)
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
  const [loadIssue, setLoadIssue] = useErrorMessage()
  const [appearanceIssue, setAppearanceIssue] = useErrorMessage()
  const [sidebarIssue, setSidebarIssue] = useErrorMessage()
  const issue = [language.issue, loadIssue, appearanceIssue, sidebarIssue].filter(Boolean).join(' · ')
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
      if (!current) throw new DisplayError(() => t('shared.timezoneError'))
      if (current.timezone === value) return
      const result = await api.updateTimezone({ timezone: value, version: current.timezoneVersion })
      if (alive.current && result.preferences) applyTimezone(result.preferences)
    } catch (reason) {
      if (ConnectError.from(reason).code !== Code.Aborted) throw reason
      timezoneConflict.current = true
      try { await refreshTimezone() } catch {}
      if (timezonePreference.current?.timezone !== value) throw new DisplayError(() => t('shared.timezoneConflict'))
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
      language.receive(value)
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
      setLoadIssue(undefined)
      setAppearanceIssue(undefined)
      setSidebarIssue(undefined)
      if (pending && !dirty.current) {
        forgetPending()
        setAppearanceIssue(new DisplayError(() => t('shared.appearanceConflict')))
      }
      if (dirty.current) void save()
    } catch (reason) {
      if (alive.current && (refreshOther || !timezonePreference.current)) setLoadIssue(new DisplayError(() => t('shared.loadSettings', { error: message(reason) })))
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
      setAppearanceIssue(undefined)
    } catch (reason) {
      if (!alive.current) return
      if (ConnectError.from(reason).code === Code.Aborted) {
        let result
        try {
          result = await api.getPreferences({}).then((result) => result.preferences!)
        } catch {
          setAppearanceIssue(new DisplayError(() => t('shared.loadAppearance')))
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
        setAppearanceIssue(new DisplayError(() => t('shared.appearanceConflict')))
      } else setAppearanceIssue(new DisplayError(() => t('shared.saveAppearance', { error: message(reason) })))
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
    if (sidebarWriting.current) throw new DisplayError(() => t('shared.savingSidebar'))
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
      setSidebarIssue(undefined)
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted) {
        const result = await api.getPreferences({}).then((result) => result.preferences!)
        if (!alive.current) return
        applySidebar(result.sidebar, result.sidebarVersion)
        pendingSidebar.current = undefined
      }
      if (alive.current) setSidebarIssue(new DisplayError(() => t('shared.sidebarError', { error: message(reason) })))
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
      value={{ language, timezone, savedTimezone: savedTimezone ?? defaultAccountTimezone, timezoneReady: !!savedTimezone,
        timezoneSaving, applyTimezone, setTimezone, appearance, sidebar, composer, composerSaving, deleteConversationFiles, setDeleteConversationFiles,
        reducedMotion, mode, ready, setAppearance, setSidebar, setComposer }}
    >
      {children}
      {(issue || saving) && (
        <div className="preference-status" role={issue ? 'alert' : 'status'}>
          {issue || t('shared.syncing')}
          {issue && (
            <button
              onClick={() => {
                if (language.retry) language.retry()
                else if (pendingSidebar.current) void setSidebar(pendingSidebar.current).catch(() => {})
                else if (dirty.current) void save()
                else void refresh()
              }}
            >{t('common.retry')}</button>
          )}
        </div>
      )}
    </PreferencesContext.Provider>
  )
}
