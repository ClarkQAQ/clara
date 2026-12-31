import { usePageRevision } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useCallback, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import type { RotateAPIKeyResponse } from '../../../../web/src/rpc/cloud/v1/accounts_pb'
import { api } from '../../../../web/src/shared/api/api'
import { apiURL } from '../../../../web/src/shared/api/requests'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'

function APIValueRow({label, value, fallback, children}: {label: string; value?: string; fallback?: string; children?: ReactNode}) {
  const report = useErrorReporter()
  const input = useRef<HTMLInputElement>(null)
  const [copied, setCopied] = useState('')

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text)
      if (input.current?.value === text) setCopied(text)
    } catch {
      if (input.current?.value !== text) return
      setCopied('')
      input.current.focus()
      input.current.select()
      report(new DisplayError(() => t('settings.copyFailed')))
    }
  }

  return <div className="setting-row account-api-key-row">
    {value ? <input type="text" className="account-api-key" aria-label={label} ref={input} value={value}
      readOnly autoComplete="off" spellCheck={false} onFocus={event => event.currentTarget.select()} /> :
      <span className="subtle">{fallback}</span>}
    <div className="settings-row-controls">
      {value && <button type="button" className="chip" aria-label={t('settings.copy', { label })} onClick={() => void copy(value)}>
        <span aria-live="polite">{copied === value ? t('common.copied') : t('common.copy')}</span>
      </button>}
      {children}
    </div>
  </div>
}

export function ModelAPIKeySettings() {
  const report = useErrorReporter()
  const [key, setKey] = useState<Pick<RotateAPIKeyResponse, 'token' | 'lastFour'> | null>()
  const [confirmRotation, setConfirmRotation] = useState(false)
  const revision = usePageRevision('api-key')
  const activeVisit = useRef<AbortSignal>(null)

  const loadKey = useCallback(async (signal: AbortSignal) => {
    setKey(undefined)
    try {
      const current = await api.getAPIKey({readOnly: true}, {signal})
      if (!signal.aborted) setKey(current)
    } catch (reason) {
      if (signal.aborted) return
      setKey(null)
      report(reason)
    }
  }, [report])

  useLayoutEffect(() => {
    const controller = new AbortController()
    activeVisit.current = controller.signal
    void loadKey(controller.signal)
    return () => controller.abort()
  }, [loadKey, revision])

  async function rotateKey() {
    const signal = activeVisit.current
    if (!signal || signal.aborted) return
    try {
      const current = await api.rotateAPIKey({})
      if (signal.aborted) return
      setKey(current)
    } catch (reason) {
      if (!signal.aborted) throw reason
    }
  }

  return <>
    <SettingsGroup title={t('settings.modelKey')}>
      <APIValueRow label={t('settings.endpoint')} value={apiURL('/v1').href} />
      {!key ? <div className="setting-row account-api-key-row">
        <span className="subtle" role="status">{key === undefined ? t('settings.loadingKey') : t('settings.keyError')}</span>
        {key === null && <div className="settings-row-controls">
          <button type="button" className="chip" onClick={() => {
            if (activeVisit.current) void loadKey(activeVisit.current)
          }}>{t('common.retry')}</button>
        </div>}
      </div> : <APIValueRow label={t('settings.apiKey')} value={key.token} fallback={key.lastFour ? '••••' + key.lastFour : t('settings.noKeys')}>
        <button type="button" className="chip" onClick={event => {
          event.currentTarget.focus({preventScroll: true})
          setConfirmRotation(true)
        }}>{t('settings.rotate')}</button>
      </APIValueRow>}
    </SettingsGroup>
    {confirmRotation && <ConfirmAction action={{
      title: t('settings.activity.rotate'),
      description: t('settings.rotateWarning'),
      label: t('settings.rotate'),
      danger: true,
      run: rotateKey,
    }} close={() => setConfirmRotation(false)} />}
  </>
}
