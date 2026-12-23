import { useState } from 'react'
import { AuthenticatorCodeForm } from './account-mfa'
import { api } from '../../shared/api/api'
import { appPages, canonicalPagePath } from '../../app/routing/app-routes'
import { isMfaChallenge } from '../../shared/api/browser-session'
import { authorizeDesktop } from './desktop-api'
import { DisplayError, errorMessage, errorReason } from '../../shared/errors/errors'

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
  const [error, setError] = useState('')
  const [verify, setVerify] = useState(false)

  async function authorize() {
    if (!request) return
    const {code} = await authorizeDesktop(request.redirect, request.challenge)
    if (!code) throw new DisplayError('未获取到设备授权码')
    const callback = new URL(request.callback)
    callback.search = new URLSearchParams({code, state: request.state}).toString()
    location.assign(callback)
  }

  async function confirm() {
    if (!request || busy) return
    setBusy(true)
    setError('')
    try { await authorize() }
    catch (reason) {
      if (errorReason(reason) === 'mfa_reauth_required') setVerify(true)
      else setError(errorMessage(reason))
      setBusy(false)
    }
  }

  function cancel() {
    if (!request) return
    const callback = new URL(request.callback)
    callback.search = new URLSearchParams({error: 'access_denied', state: request.state}).toString()
    location.assign(callback)
  }

  if (verify) return <main className="login"><AuthenticatorCodeForm className="login-card" primary="验证并授权" cancel={cancel} submit={async code => {
    await api.verifySessionAuthenticator({code})
    await authorize()
  }}>
    {mark}<h1>两步验证</h1>
  </AuthenticatorCodeForm></main>

  return <main className="login"><section className="login-card" aria-busy={busy}>
    {mark}
    <h1>授权 Clara Code</h1>
    {request ? <>
      <p className="subtle account-nostr-pubkey">{identity}</p>
      <p>允许 Clara Code 调用此账号的 Cloud 模型，用量计入此账号。</p>
      <p>仅在运行 <code>clara-code device</code> 时，Cloud Agent 可在这台设备上读写文件、执行命令。</p>
      {error && <div role="alert" className="error">{error}</div>}
      <button type="button" className="primary" disabled={busy} onClick={() => void confirm()}>{busy ? '正在授权…' : '授权'}</button>
      <button type="button" className="plain" disabled={busy} onClick={cancel}>取消</button>
    </> : <>
      <p role="alert" className="error">授权链接无效，请在设备上重新发起授权。</p>
      <a className="chip" href={appPages.home}>返回 Clara</a>
    </>}
  </section></main>
}
