import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { rich, t } from '../../../web/src/shared/i18n'
import { useState } from 'react'
import { AuthenticatorCodeForm } from './account-mfa'
import { api } from '../../../web/src/shared/api/api'
import { appPages, canonicalPagePath } from '../../../web/src/app/routing/app-routes'
import { isMfaChallenge } from './browser-session'
import { authorizeDesktop, decideDeviceGrant } from './desktop-api'
import { DisplayError, errorReason } from '../../../web/src/shared/errors/errors'

const returnKey = 'clara.desktop.authorization'

function readRequest(search: string) {
  const query = new URLSearchParams(search)
  if (query.get('device') === '1') return {kind: 'device' as const, code: query.get('user_code') ?? ''}
  const redirect = query.get('redirect_uri')
  const challenge = query.get('code_challenge')
  const state = query.get('state')
  if (!redirect || !challenge || !state || !/^[\w-]{43}$/.test(challenge) || state.length > 256) return
  try {
    const callback = new URL(redirect)
    if (callback.protocol === 'http:' && callback.hostname === '127.0.0.1' && callback.port &&
      callback.pathname === '/oauth/callback' && !callback.username && !callback.password && !callback.search && !callback.hash) {
      return {kind: 'browser' as const, redirect, callback, challenge, state}
    }
  } catch { /* Invalid authorization link. */ }
}

export function rememberDesktopAuthorization() {
  if (canonicalPagePath(location.pathname) === appPages.desktopAuthorize && readRequest(location.search)) {
    sessionStorage.setItem(returnKey, location.search)
  }
}

export function restoreDesktopAuthorization() {
  const pending = sessionStorage.getItem(returnKey)
  const hash = new URLSearchParams(location.hash.slice(1))
  if (!pending || location.pathname !== appPages.home || !(hash.has('auth') || hash.has('auth-error') || isMfaChallenge(hash.get('mfa')))) return
  sessionStorage.removeItem(returnKey)
  if (readRequest(pending)) history.replaceState(null, '', appPages.desktopAuthorize + pending + location.hash)
}

export function DesktopAuthorization({identity, mark}: {identity: string; mark: React.ReactNode}) {
  const [request] = useState(() => readRequest(location.search))
  const [code, setCode] = useState(request?.kind === 'device' ? request.code : '')
  const [action, setAction] = useState<'approve' | 'deny'>()
  const busy = action !== undefined
  const [error, setFailure] = useErrorMessage()
  const [verify, setVerify] = useState<boolean>()
  const [result, setResult] = useState<boolean>()

  async function decide(approve: boolean) {
    if (!request) return
    if (request.kind === 'device') {
      await decideDeviceGrant(code.trim(), approve)
      setResult(approve)
      return
    }
    const callback = new URL(request.callback)
    const query = new URLSearchParams({state: request.state})
    if (approve) {
      const grant = await authorizeDesktop(request.redirect, request.challenge)
      if (!grant.code) throw new DisplayError(() => t('auth.deviceCode'))
      query.set('code', grant.code)
    } else {
      query.set('error', 'access_denied')
    }
    callback.search = query.toString()
    location.assign(callback)
  }

  async function confirm(approve: boolean) {
    if (!request || busy) return
    setAction(approve ? 'approve' : 'deny')
    setFailure(undefined)
    try { await decide(approve) }
    catch (reason) {
      if (errorReason(reason) === 'mfa_reauth_required') setVerify(approve)
      else setFailure(reason)
      setAction(undefined)
    }
  }

  if (result !== undefined) return <main className="login"><section className="login-card" role="status">
    {mark}
    <h1>{result ? t('auth.deviceApproved') : t('auth.deviceDenied')}</h1>
    <a className="chip" href={appPages.home}>{t('auth.back')}</a>
  </section></main>

  if (verify !== undefined) return <main className="login"><AuthenticatorCodeForm className="login-card"
    primary={verify ? t('auth.verifyDevice') : t('auth.verifyDenial')}
    cancel={() => request?.kind === 'browser' ? void confirm(false) : setVerify(undefined)}
    submit={async value => {
      await api.verifySessionAuthenticator({code: value})
      setVerify(undefined)
      await confirm(verify)
    }}>
    {mark}<h1>{t('auth.twoStep')}</h1>
  </AuthenticatorCodeForm></main>

  const disabled = busy || (request?.kind === 'device' && !code.trim())
  return <main className="login"><form className="login-card" aria-busy={busy} onSubmit={event => {
    event.preventDefault()
    if (!disabled) void confirm(true)
  }}>
    {mark}
    <h1>{t('auth.authorizeCode')}</h1>
    {request ? <>
      <p className="subtle account-nostr-pubkey">{identity}</p>
      {request.kind === 'device' && <label>{request.code ? t('auth.checkUserCode') : t('auth.enterUserCode')}
        <input className="device-user-code" value={code} onChange={event => {
          setCode(event.target.value.toUpperCase())
          setFailure(undefined)
        }} autoFocus={!request.code} autoComplete="off" autoCapitalize="characters" spellCheck={false}
        placeholder="XXXX-XXXX" readOnly={busy} required />
      </label>}
      <p>{t('auth.codeUse')}</p>
      <p>{rich('auth.deviceUse', { command: <code>clara-code device</code> })}</p>
      {error && <div role="alert" className="error">{error}</div>}
      <button className="primary" disabled={disabled}>{action === 'approve' ? t('auth.authorizing') : t('auth.authorize')}</button>
      <button type="button" className="plain" disabled={disabled} onClick={() => void confirm(false)}>
        {request.kind === 'device' ? t('auth.denyDevice') : t('common.cancel')}
      </button>
    </> : <>
      <p role="alert" className="error">{t('auth.invalidAuthorization')}</p>
      <a className="chip" href={appPages.home}>{t('auth.back')}</a>
    </>}
  </form></main>
}
