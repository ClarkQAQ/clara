import { useErrorMessage } from '../errors/use-error-message'
import { t } from '../i18n'
import { useLocalePreference } from './locale-preference'
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from '../api/api'
import { DisplayError, errorMessage as message } from '../errors/errors'
import { defaultAccountTimezone, supportsAccountTimezone } from '../lib/timezone-options'
import type { ConversationWorkspaceSidebarSettings } from '../../rpc/cloud/v1/conversations_pb'
import { ComposerSettingsSchema, type Preferences, type SidebarSettings } from '../../rpc/cloud/v1/preferences_pb'
import { type TimezonePreference, defaultComposer, defaultSidebar, type ComposerChanges, PreferencesContext } from './preferences-context'
import { resolvedMode, applyAppearance } from './appearance'
import { useAppearanceSync } from './appearance-sync'
import { usePageChange } from '../api/page-events'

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
  const sync = useAppearanceSync(account)
  const {appearance, setAppearance, saving} = sync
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
  const appearanceIssue = sync.error ? t('shared.saveAppearance', { error: message(sync.error) }) : ''
  const [sidebarIssue, setSidebarIssue] = useErrorMessage()
  const issue = [language.issue, loadIssue, appearanceIssue, sidebarIssue].filter(Boolean).join(' · ')
  const sidebarVersion = useRef(0n)
  const sidebarWriting = useRef(false)
  const pendingSidebar = useRef<SidebarSettings>(undefined)
  const request = useRef(0)
  const alive = useRef(true)
  const mode = resolvedMode(appearance)
  const reducedMotion =
    appearance.reducedMotion === 'on' ||
    (appearance.reducedMotion === 'system' && matchMedia('(prefers-reduced-motion: reduce)').matches)
  function applySidebar(value: SidebarSettings | undefined, version: bigint) {
    if (version < sidebarVersion.current) return
    sidebarVersion.current = version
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

  function receive(value: Preferences) {
    language.receive(value)
    applyTimezone(value)
    sync.receive(value)
    applySidebar(value.sidebar, value.sidebarVersion)
    if (value.composerVersion >= composerVersion.current) {
      composerVersion.current = value.composerVersion
      setComposerState(value.composer ?? defaultComposer())
    }
    setDeleteConversationFilesState(value.deleteConversationFiles)
    setReady(true)
    setLoadIssue(undefined)
  }

  usePageChange('preferences', change => {
    if (!change?.preferences) return
    request.current++
    receive(change.preferences)
  })

  async function refresh() {
    const generation = ++request.current
    const deletionRevision = deletionPreferenceRevision.current
    try {
      const {preferences} = await api.getPreferences({})
      if (alive.current && generation === request.current && preferences && deletionRevision === deletionPreferenceRevision.current) receive(preferences)
    } catch (reason) {
      if (alive.current && generation === request.current) setLoadIssue(new DisplayError(() => t('shared.loadSettings', {error: message(reason)})))
    }
  }

  async function setSidebar(value: SidebarSettings) {
    if (sidebarWriting.current) throw new DisplayError(() => t('shared.savingSidebar'))
    sidebarWriting.current = true
    request.current++
    pendingSidebar.current = value
    try {
      const result = await api
        .updateSidebarSettings({ sidebar: value, version: sidebarVersion.current })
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
      if (!alive.current || result.preferences!.composerVersion < composerVersion.current) return
      composerVersion.current = result.preferences!.composerVersion
      setComposerState(result.preferences!.composer ?? defaultComposer())
    } catch (reason) {
      if (ConnectError.from(reason).code === Code.Aborted) {
        const result = await api.getPreferences({})
        if (alive.current && result.preferences!.composerVersion >= composerVersion.current) {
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
    const system = () => setSystemTick((value) => value + 1)
    const media = [
      matchMedia('(prefers-color-scheme: light)'),
      matchMedia('(prefers-reduced-motion: reduce)'),
    ]
    media.forEach((m) => m.addEventListener('change', system))
    return () => {
      alive.current = false
      request.current++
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
      {sync.conflict && !issue && <div className="preference-status" role="alert">
        {t('shared.appearanceConflict', {fields: sync.conflict})}
        <button onClick={sync.dismiss}>{t('common.close')}</button>
      </div>}
      {(issue || (saving && !sync.conflict)) && (
        <div className="preference-status" role={issue ? 'alert' : 'status'}>
          {issue || t('shared.syncing')}
          {issue && (
            <button
              onClick={() => {
                if (language.retry) language.retry()
                else if (pendingSidebar.current) void setSidebar(pendingSidebar.current).catch(() => {})
                else if (sync.error) void sync.save()
                else void refresh()
              }}
            >{t('common.retry')}</button>
          )}
        </div>
      )}
    </PreferencesContext.Provider>
  )
}
