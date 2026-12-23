import { useErrorMessage } from '../../shared/errors/use-error-message'
import { rich, t } from '../../shared/i18n'
import { useState } from 'react'
import { AuthenticatorCodeForm } from './account-mfa'
import { api } from '../../shared/api/api'
import { appPages, canonicalPagePath } from '../../app/routing/app-routes'
import { isMfaChallenge } from '../../shared/api/browser-session'
import { authorizeDesktop } from './desktop-api'
import { DisplayError, errorReason } from '../../shared/errors/errors'

const returnKey = 'clara.desktop.authorization'

function readRequest(search: string) {
  const query = new URLSearchParams(search)
  const redirect = query.get('redirect_uri')
  const challenge = query.get('code_challenge')
  const state = query.get('state')
  if (!redirect || !challenge || !state || !/^[\w-]{43}$/.test(challenge) || state.length > 256) return
  try {
    const callback = new URL(redirect)
    if (callback.protocol === 'http:' && callback.hostname === '127.0.0.1' && callback.port &&
      callback.pathname === '/oauth/callback' && !callback.username && !callback.password && !callback.search && !callback.hash) {
      return {redirect, callback, challenge, state}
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
  const [busy, setBusy] = useState(false)
  const [error, setFailure] = useErrorMessage()
  const [verify, setVerify] = useState(false)

  async function authorize() {
    if (!request) return
    const {code} = await authorizeDesktop(request.redirect, request.challenge)
    if (!code) throw new DisplayError(() => t('auth.deviceCode'))
    const callback = new URL(request.callback)
    callback.search = new URLSearchParams({code, state: request.state}).toString()
    location.assign(callback)
  }

  async function confirm() {
    if (!request || busy) return
    setBusy(true)
    setFailure(undefined)
    try { await authorize() }
    catch (reason) {
      if (errorReason(reason) === 'mfa_reauth_required') setVerify(true)
      else setFailure(reason)
      setBusy(false)
    }
  }

  function cancel() {
    if (!request) return
    const callback = new URL(request.callback)
    callback.search = new URLSearchParams({error: 'access_denied', state: request.state}).toString()
    location.assign(callback)
  }

  if (verify) return <main className="login"><AuthenticatorCodeForm className="login-card" primary={t('auth.verifyDevice')} cancel={cancel} submit={async code => {
    await api.verifySessionAuthenticator({code})
    await authorize()
  }}>
    {mark}<h1>{t('auth.twoStep')}</h1>
  </AuthenticatorCodeForm></main>

  return <main className="login"><section className="login-card" aria-busy={busy}>
    {mark}
    <h1>{t('auth.authorizeCode')}</h1>
    {request ? <>
      <p className="subtle account-nostr-pubkey">{identity}</p>
      <p>{t('auth.codeUse')}</p>
      <p>{rich('auth.deviceUse', { command: <code>clara-code device</code> })}</p>
      {error && <div role="alert" className="error">{error}</div>}
      <button type="button" className="primary" disabled={busy} onClick={() => void confirm()}>{busy ? t('auth.authorizing') : t('auth.authorize')}</button>
      <button type="button" className="plain" disabled={busy} onClick={cancel}>{t('common.cancel')}</button>
    </> : <>
      <p role="alert" className="error">{t('auth.invalidAuthorization')}</p>
      <a className="chip" href={appPages.home}>{t('auth.back')}</a>
    </>}
  </section></main>
}
