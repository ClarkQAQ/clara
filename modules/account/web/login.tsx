import { webTimeouts } from '../../../web/src/shared/api/timeouts'
import { rich, t } from '../../../web/src/shared/i18n'
import { LanguageSelect } from '../../../web/src/shared/i18n/language-select'
import React, { useCallback, useEffect, useState } from 'react'
import { KeyRound } from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { acceptBrowserSession } from './accept-session'
import { api, loadWebTimeouts } from '../../../web/src/shared/api/api'
import { apiURL } from '../../../web/src/shared/api/requests'
import { browserId } from './browser-session'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { DisplayError, errorMessage, isFormError } from '../../../web/src/shared/errors/errors'
import type { Account } from '../../../web/src/rpc/cloud/v1/accounts_pb'
import { AuthenticatorCodeForm } from './account-mfa'
import { assertPasskey, passkeyError, supportsPasskeys } from './account-security-auth'
import { NostrDialog, nostrLogin } from './nostr-auth'
import { isManagementPath } from '@clara/settings/web/settings-route'
import { usePwaUpdateGuard } from '../../../web/src/app/pwa/pwa-context'
import { useServerStatus } from '../../../web/src/shared/api/server-status'
import { pendingManagementLogin } from '@clara/admin/web/admin-route'
import { rememberShareLogin } from '@clara/sharing/web/share-route'
import { claraBrandName } from '@clara/personal-agent/web/personal-agent-name'
import { rememberDesktopAuthorization } from './desktop-auth'
import { browserTimezone } from '../../../web/src/shared/lib/timezone-options'
import { isConnectionFailure, useRetryOnReconnect } from './use-retry-on-reconnect'

export function ClaraMark() {
  return <img className="clara-brand-mark" src="/assets/clara/brand-mark.png" alt="" />
}

function oidcLoginURL(provider: string, browser: string) {
  const url = apiURL('/oidc/' + encodeURIComponent(provider) + '/start')
  url.searchParams.set('timezone', browserTimezone())
  url.searchParams.set('browser_id', browser)
  return url.href
}

export function Login({onLogin, notice, inviteToken, initialMfaChallenge, cancelInitialMfa}: {
  onLogin: (account: Account) => void; notice?: string; inviteToken?: string
  initialMfaChallenge?: string | null; cancelInitialMfa?: () => void
}) {
  const [register, setRegister] = useState(false)
  const [busy, setBusy] = useState<'password' | 'passkey'>()
  const [nostrOpen, setNostrOpen] = useState(false)
  const [mfaChallenge, setMfaChallenge] = useState(initialMfaChallenge ?? '')
  const [credentialsEntered, setCredentialsEntered] = useState(false)
  const [oidcBrowserId, setOIDCBrowserId] = useState('')
  const [methods, setMethods] = useState({registration:false, oidc:[] as string[], passkeysEnabled:false, passkeyOrigin:'', nostrEnabled:false})
  const [methodsFailed, setMethodsFailed] = useState(false)
  const [methodsAttempt, setMethodsAttempt] = useState(0)
  const report = useErrorReporter()
  const {status: serverStatus, retry: probeServer} = useServerStatus()
  const retryMethods = useCallback(() => setMethodsAttempt(value => value + 1), [])
  useRetryOnReconnect(methodsFailed, retryMethods)
  usePwaUpdateGuard({dirty: credentialsEntered || !!mfaChallenge, busy: !!busy || nostrOpen})
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    setMethodsFailed(false)
    void browserId().then(value => {
      if (!signal.aborted) setOIDCBrowserId(value)
    }).catch(reason => {
      if (!signal.aborted) report(reason)
    })
    void loadWebTimeouts().then(() => api.getAuthMethods({}, {signal, timeoutMs: webTimeouts.http_timeout})).then(result => {
      if (!signal.aborted) setMethods(result)
    }).catch(reason => {
      if (signal.aborted) return
      if (isConnectionFailure(reason)) {
        setMethodsFailed(true)
        probeServer()
      } else report(reason)
    })
    return () => controller.abort()
  }, [methodsAttempt, probeServer, report])
  const [failure, setFailure] = useState<{reason: unknown; passkey: boolean}>()
  const error = failure && ((failure.passkey && passkeyError(failure.reason)) || errorMessage(failure.reason))
  async function completeLogin(result: {account?: Account; token: string; mfaChallenge?: string}, signal?: AbortSignal) {
    signal?.throwIfAborted()
    if (result.mfaChallenge) {
      setMfaChallenge(result.mfaChallenge)
      setCredentialsEntered(false)
      setNostrOpen(false)
      return
    }
    if (!result.account || !result.token) throw new DisplayError(() => t('auth.accountFailed'))
    const account = await acceptBrowserSession(result.token, signal)
    signal?.throwIfAborted()
    onLogin(account)
  }
  async function signIn(method: 'password' | 'passkey', action: () => Promise<{account?: Account; token: string; mfaChallenge?: string}>) {
    if (busy) return
    setBusy(method)
    setFailure(undefined)
    try {
      await completeLogin(await action())
    } catch (reason) {
      const browserError = method === 'passkey' ? passkeyError(reason) : undefined
      if (browserError || isFormError(reason) || ConnectError.from(reason).code === Code.Unauthenticated) {
        setFailure({reason, passkey: !!browserError})
      }
      else report(reason)
    } finally { setBusy(undefined) }
  }
  function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const payload = {email: String(form.get('email')), password: String(form.get('password'))}
    void signIn('password', async () => {
      const input = {...payload, browserId: await browserId()}
      return register ? api.register({...input, timezone: browserTimezone()}) : api.login(input)
    })
  }
  if (mfaChallenge) {
    const verification = <AuthenticatorCodeForm className={inviteToken ? 'share-landing-auth' : 'login-card'} primary={t('auth.verifyLogin')}
      cancelLabel={t('auth.backToLogin')} cancel={() => { setMfaChallenge(''); cancelInitialMfa?.() }} submit={async code => {
        await completeLogin(await api.completeMFALogin({challenge: mfaChallenge, code}))
      }} footer={<LanguageSelect />}>
      {inviteToken ? <h2>{t('auth.twoStep')}</h2> : <><ClaraMark /><h1>{t('auth.twoStep')}</h1></>}
    </AuthenticatorCodeForm>
    return inviteToken ? verification : <main className="login">{verification}</main>
  }
  const form = <>
    <form onSubmit={submit} className={inviteToken ? 'share-landing-auth' : 'login-card'} onInput={event => {
      const fields = new FormData(event.currentTarget)
      setCredentialsEntered(!!(fields.get('email') || fields.get('password')))
    }}>
      {!inviteToken && <><ClaraMark /><h1>{claraBrandName}</h1></>}
      <label>{t('auth.email')}<input type="email" name="email" required autoComplete="username" /></label>
      <label>{t('auth.password')}<input type="password" name="password" required autoComplete={register ? 'new-password' : 'current-password'} /></label>
      {(error||notice) && <div role="alert" className="error">{error||notice}</div>}
      <button className="primary" disabled={!!busy}>{register ? t('auth.register') : t('auth.signIn')}</button>
      {methodsFailed && serverStatus === 'reachable' && <div className="subtle">{rich('auth.methodsFailed', { retry: <button type="button" className="plain" onClick={retryMethods}>{t('common.retry')}</button> })}</div>}
      {!register && methods.passkeysEnabled && supportsPasskeys(methods.passkeyOrigin) && <button type="button" className="chip login-passkey" disabled={!!busy}
        onClick={() => void signIn('passkey', async () => api.finishPasskeyLogin({
          ...await assertPasskey('login'), browserId: await browserId(),
        }))}>
        <KeyRound aria-hidden="true" />{busy === 'passkey' ? t('auth.checkingPasskey') : t('auth.passkey')}
      </button>}
      {!register && methods.nostrEnabled && <button type="button" className="chip" disabled={!!busy}
        onClick={() => setNostrOpen(true)}>{t('auth.nostr')}</button>}
      {methods.registration && <button type="button" className="plain" disabled={!!busy} onClick={() => {setRegister(!register); setFailure(undefined)}}>{register ? t('auth.existing') : t('auth.new')}</button>}
      {!register && oidcBrowserId && methods.oidc.map(name => <a className="chip" key={name} href={oidcLoginURL(name, oidcBrowserId)} onClick={() => {
        rememberShareLogin(inviteToken)
        rememberDesktopAuthorization()
        const path = location.pathname
        if (isManagementPath(path)) sessionStorage.setItem(pendingManagementLogin, path)
        else sessionStorage.removeItem(pendingManagementLogin)
      }}>{t('auth.provider', { name })}</a>)}
      <LanguageSelect />
    </form>
    {nostrOpen && <NostrDialog title={t('auth.nostr.title')} primary={t('auth.signIn')} close={() => setNostrOpen(false)} action={async request => {
      const result = await nostrLogin(browserTimezone(), request)
      request.signal.throwIfAborted()
      await completeLogin(result, request.signal)
    }} />}
  </>
  return inviteToken ? form : <main className="login">{form}</main>
}
