import { useLayoutEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import type { Preferences } from '../../rpc/cloud/v1/preferences_pb'
import { api } from '../api/api'
import { errorMessage } from '../errors/errors'
import { t, type Locale } from '../i18n'
import { applyLocale, browserLocale, fallbackLocale, isLocale } from '../i18n/locale'

export function useLocalePreference(account: string) {
  const cacheKey = 'clara.locale.' + account
  const alive = useRef(true)
  const version = useRef<bigint | undefined>(undefined)
  const writing = useRef(false)
  const pending = useRef<Locale | undefined>(undefined)
  const [saving, setSaving] = useState(false)
  const [ready, setReady] = useState(false)
  const [error, setError] = useState<unknown>()

  useLayoutEffect(() => {
    alive.current = true
    let cached
    try { cached = localStorage.getItem(cacheKey) } catch {}
    applyLocale(isLocale(cached) ? cached : browserLocale())
    return () => { alive.current = false }
  }, [cacheKey])

  function accept(value: Preferences) {
    if (value.localeVersion < (version.current ?? 0n)) return
    version.current = value.localeVersion
    pending.current = undefined
    setError(undefined)
    const next = isLocale(value.locale) ? value.locale : fallbackLocale
    applyLocale(next)
    try { localStorage.setItem(cacheKey, next) } catch {}
  }

  function receive(value: Preferences) {
    if (!alive.current || (writing.current && value.localeVersion === version.current) || value.localeVersion < (version.current ?? 0n)) return
    setReady(true)
    if (pending.current && value.locale !== pending.current && value.localeVersion === version.current) return
    if (value.locale) {
      accept(value)
    } else {
      version.current = value.localeVersion
      void save(browserLocale(), true)
    }
  }

  async function save(next: Locale, initializing = false) {
    if (writing.current || version.current === undefined) return
    writing.current = true
    pending.current = next
    applyLocale(next)
    setSaving(true)
    setError(undefined)
    try {
      const {preferences} = await api.updateLocale({ locale: next, version: version.current })
      if (!alive.current) return
      if (!preferences) throw new Error('Missing locale preferences')
      accept(preferences)
    } catch (reason) {
      if (!alive.current) return
      if (ConnectError.from(reason).code === Code.Aborted) {
        try {
          const {preferences} = await api.getPreferences({})
          if (!alive.current) return
          if (preferences) {
            accept(preferences)
            if (initializing || next === preferences.locale) return
            pending.current = next
          }
        } catch (reloadError) {
          if (alive.current) setError(reloadError)
          return
        }
      }
      setError(reason)
    } finally {
      writing.current = false
      if (alive.current) setSaving(false)
    }
  }

  const retry = pending.current
  const issue = error && ConnectError.from(error).code === Code.Aborted
    ? t('common.localeConflict')
    : error ? t('common.localeFailed', { error: errorMessage(error) }) : ''
  return { ready, saving, save, receive, issue, retry: retry ? () => void save(retry) : undefined }
}
