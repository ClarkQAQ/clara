import { equals, toJson } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { useEffect, useRef, useState } from 'react'
import { AppearanceSettingsSchema, type AppearanceSettings, type Preferences } from '../../rpc/cloud/v1/preferences_pb'
import { t, locale, type PlainTag } from '../i18n'
import { api } from '../api/api'
import { cachedAppearance, parseAppearance, validAppearance } from './appearance'

const labels: Record<string, PlainTag> = {
  mode: 'settings.mode', separateModes: 'settings.separate', separateInitialized: 'settings.separate',
  reducedMotion: 'settings.reducedMotion', smartPunctuation: 'settings.punctuation', fullWidth: 'settings.fullWidth',
  diffStyle: 'settings.diff', expandExecution: 'settings.expandExecution', preset: 'settings.theme', accent: 'settings.accent',
  interfaceSize: 'settings.interfaceSize', contentSize: 'settings.contentSize', codeSize: 'settings.codeSize', contrast: 'settings.contrast',
  lightBackground: 'settings.background', darkBackground: 'settings.background',
  lightForeground: 'settings.foreground', darkForeground: 'settings.foreground',
}

function conflictLabel(path: string) {
  const [profile, key] = path.split('.')
  const target = profile === 'shared' ? key.startsWith('dark') ? 'dark' : key.startsWith('light') ? 'light' : '' : profile
  const label = t(labels[key] ?? 'settings.appearance')
  if (!target) return label
  return (target === 'dark' ? t('settings.dark') : t('settings.light')) + ' · ' + label
}

export function mergeAppearance(base: AppearanceSettings, local: AppearanceSettings, remote: AppearanceSettings) {
  const conflicts: string[] = []
  function merge<T extends object>(before: T, mine: T, saved: T, profile = '') {
    const result = {...saved}
    for (const key of Object.keys(mine) as (keyof T)[]) {
      if (typeof mine[key] === 'object' || mine[key] === before[key] || mine[key] === saved[key]) continue
      if (saved[key] === before[key]) result[key] = mine[key]
      else conflicts.push(profile + '.' + String(key))
    }
    return result
  }
  const appearance = merge(base, local, remote)
  for (const key of ['light', 'dark', 'shared'] as const) {
    appearance[key] = merge(base[key]!, local[key]!, remote[key]!, key)
  }
  return {appearance, conflicts}
}

export function useAppearanceSync(account: string) {
  const [appearance, display] = useState(() => cachedAppearance(account))
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<unknown>()
  const [conflicts, setConflicts] = useState<string[]>([])
  const latest = useRef(appearance)
  const base = useRef(appearance)
  const version = useRef<bigint>(undefined)
  const writing = useRef(false)
  const deferred = useRef<Preferences>(undefined)
  const alive = useRef(true)
  const timer = useRef<number>(undefined)
  const pendingKey = 'clara.appearance-pending.' + account

  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
      window.clearTimeout(timer.current)
    }
  }, [account])

  function dirty() {
    return version.current !== undefined && (version.current === 0n || !equals(AppearanceSettingsSchema, latest.current, base.current))
  }

  function show(value: AppearanceSettings) {
    latest.current = value
    display(value)
    try {
      const data = toJson(AppearanceSettingsSchema, value)
      localStorage.setItem('clara.appearance.' + account, JSON.stringify(data))
      if (dirty() || writing.current) {
        sessionStorage.setItem(pendingKey, JSON.stringify({version: String(version.current),
          base: toJson(AppearanceSettingsSchema, base.current), appearance: data}))
      } else sessionStorage.removeItem(pendingKey)
    } catch {}
  }

  function restore(saved: AppearanceSettings, revision: bigint) {
    try {
      const raw = sessionStorage.getItem(pendingKey) ?? localStorage.getItem(pendingKey)
      if (!raw) return saved
      const pending = JSON.parse(raw)
      const mine = parseAppearance(pending.appearance)
      if (pending.version === String(revision)) return mine
      if (pending.base) {
        const result = mergeAppearance(parseAppearance(pending.base), mine, saved)
        setConflicts(result.conflicts)
        return result.appearance
      }
      setConflicts(['.appearance'])
    } catch {}
    return saved
  }

  function receive(value: Preferences) {
    const revision = value.appearanceVersion
    if (version.current !== undefined && revision < version.current) return
    if (revision === version.current) {
      if (dirty() && !timer.current && !writing.current) void save()
      return
    }
    // Wait for the write receipt before deciding whether a push is our own edit.
    if (writing.current) {
      if (!deferred.current || revision > deferred.current.appearanceVersion) deferred.current = value
      return
    }
    const saved = value.appearance ?? base.current
    let next = saved
    if (version.current === undefined) {
      next = restore(saved, revision)
      try { localStorage.removeItem(pendingKey) } catch {}
    } else if (dirty()) {
      const merged = mergeAppearance(base.current, latest.current, saved)
      if (merged.conflicts.length) setConflicts(merged.conflicts)
      next = merged.appearance
    }
    base.current = saved
    version.current = revision
    show(next)
    setError(undefined)
    if (dirty() && !timer.current) void save()
  }

  async function save() {
    if (writing.current || !dirty()) return
    const sent = latest.current
    writing.current = true
    setSaving(true)
    let reload = false
    try {
      const {preferences} = await api.updateAppearance({appearance: sent, version: version.current})
      if (!alive.current) return
      base.current = preferences!.appearance ?? sent
      version.current = preferences!.appearanceVersion
      setError(undefined)
    } catch (reason) {
      if (!alive.current) return
      if (ConnectError.from(reason).code === Code.Aborted) reload = true
      else setError(reason)
    } finally {
      writing.current = false
      if (alive.current) setSaving(false)
    }
    const update = deferred.current
    deferred.current = undefined
    show(latest.current)
    if (update && update.appearanceVersion > version.current!) receive(update)
    else if (reload) {
      try {
        const {preferences} = await api.getPreferences({})
        if (alive.current && preferences) receive(preferences)
      } catch (reason) {
        if (alive.current) setError(reason)
      }
    } else if (latest.current !== sent && !timer.current) void save()
  }

  function setAppearance(value: AppearanceSettings) {
    if (!validAppearance(value)) return
    setConflicts([])
    show(value)
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => {
      timer.current = undefined
      void save()
    }, 350)
  }

  const conflict = [...new Set(conflicts.map(conflictLabel))].join(locale() === 'en' ? ', ' : '、')
  return {appearance, setAppearance, receive, saving, error, save, conflict, dismiss: () => setConflicts([])}
}
