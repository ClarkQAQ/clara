import { watchPage } from '../../../../web/src/shared/api/page-events'
import { useEffect, useEffectEvent, useRef, useState } from 'react'
import type { CodexLogin } from '../../../../web/src/rpc/cloud/v1/models_pb'
import { api } from '../../../../web/src/shared/api/api'
import { errorReason } from '../../../../web/src/shared/errors/errors'
import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { t } from '../../../../web/src/shared/i18n'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { field } from '../../../../web/src/shared/ui/forms/form-data'

export const codexKind = 'openai-codex'

export function discardCodexLogin(draftId: string) {
  void api.cancelCodexLogin({draftId}).catch(() => {})
}

export function useCodexLoginCleanup(discard: () => void) {
  const cleanup = useEffectEvent(discard)
  useEffect(() => {
    function pageHide(event: PageTransitionEvent) {
      if (!event.persisted) cleanup()
    }
    window.addEventListener('pagehide', pageHide)
    return () => {
      window.removeEventListener('pagehide', pageHide)
      cleanup()
    }
  }, [])
}

export function CodexLoginDialog({close, authorized, limits}: {limits: () => Record<string, bigint>; close: () => void; authorized: (login: CodexLogin) => void}) {
  const [login, setLogin] = useState<CodexLogin>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useErrorMessage()
  const pending = useRef<AbortController>(null)
  const draft = useRef('')

  useCodexLoginCleanup(() => {
    pending.current?.abort()
    if (draft.current) discardCodexLogin(draft.current)
    draft.current = ''
  })

  async function start(method: 'browser' | 'device_code') {
    const request = new AbortController()
    pending.current = request
    setBusy(true)
    setError(undefined)
    try {
      // Collect the draft ID even if the dialog closes while the provider is starting.
      const result = await api.startCodexLogin({method, limitOverrides: limits()})
      if (request.signal.aborted) return discardCodexLogin(result.draftId)
      draft.current = result.draftId
      setLogin(result)
    } catch (reason) {
      if (!request.signal.aborted) setError(reason)
    } finally {
      if (!request.signal.aborted) setBusy(false)
    }
  }

  function fail(reason: unknown) {
    setError(reason)
    if (['codex_login_expired', 'codex_login_denied'].includes(errorReason(reason))) {
      draft.current = ''
      setLogin(undefined)
    }
  }

  async function finish(callbackUrl = '') {
    if (!login || busy) return
    const request = new AbortController()
    pending.current = request
    setBusy(true)
    setError(undefined)
    try {
      const result = await api.finishCodexLogin({draftId: login.draftId, callbackUrl}, {signal: request.signal})
      if (request.signal.aborted) return
      if (result.status === 'authorized') {
        draft.current = ''
        authorized(result)
      } else {
        setLogin({...login, interval: result.interval || login.interval})
      }
    } catch (reason) {
      if (request.signal.aborted) return
      fail(reason)
    } finally {
      if (!request.signal.aborted) setBusy(false)
    }
  }

  const complete = useEffectEvent((result: CodexLogin) => {
    draft.current = ''
    authorized(result)
  })
  useEffect(() => {
    if (!login || busy || error) return
    const controller = new AbortController()
    async function watch(id: string) {
      try {
        for await (const result of watchPage('loginId', id, controller.signal)) {
          if (!controller.signal.aborted && result.status === 'authorized') complete(result)
        }
      } catch (reason) {
        if (!controller.signal.aborted) fail(reason)
      }
    }
    void watch(login.draftId)
    return () => controller.abort()
  }, [login, busy, error])

  return <Dialog title={t('admin.codex.authorize')} close={close} className="codex-login">
    <form className="work-form panel-edit" onSubmit={event => {
      event.preventDefault()
      void finish(field(new FormData(event.currentTarget), 'callback'))
    }}>
      {!login && <div className="config-grid">
        <button type="button" className="chip" disabled={busy} onClick={() => void start('browser')}>{t('admin.codex.browser')}</button>
        <button type="button" className="chip" disabled={busy} onClick={() => void start('device_code')}>{t('admin.codex.device')}</button>
      </div>}
      {!login && busy && <span className="subtle" role="status">{t('common.loading')}</span>}
      {login && <>
        {login.userCode && <label>{t('admin.codex.code')}
          <input value={login.userCode} readOnly onFocus={event => event.currentTarget.select()} />
        </label>}
        <a href={login.authorizationUrl || login.verificationUrl} target="_blank" rel="noreferrer">{t('admin.codex.open')}</a>
        {login.authorizationUrl && <label>{t('admin.codex.callback')}
          <input name="callback" required spellCheck={false} autoComplete="off" />
        </label>}
        {!error && <span className="subtle" role="status">{t('admin.codex.waiting')}</span>}
      </>}
      {error && <p className="error" role="alert">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" onClick={close}>{t('common.cancel')}</button>
        {login?.authorizationUrl && <button className="primary" disabled={busy}>{t('common.confirm')}</button>}
        {login && error && <button type="button" className="chip" disabled={busy} onClick={() => void finish()}>{t('common.retry')}</button>}
      </div>
    </form>
  </Dialog>
}
