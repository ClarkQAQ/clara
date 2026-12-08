import { useEffect, useState, type FormEvent } from 'react'
import { appPages, canonicalPagePath } from './app-routes'
import { authorizeDesktop, nativeRequest, type DesktopStatus } from './desktop-api'
import { DisplayError, errorMessage, reasonMessage } from './errors'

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
  if (!pending || location.pathname !== appPages.home || !(hash.has('auth') || hash.has('auth-error'))) return
  sessionStorage.removeItem(returnKey)
  if (readRequest(pending)) history.replaceState(null, '', appPages.desktopAuthorize + pending + location.hash)
}

export function DesktopAuthorization({identity, mark}: {identity: string; mark: React.ReactNode}) {
  const [request] = useState(() => readRequest(location.search))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function confirm() {
    if (!request || busy) return
    setBusy(true)
    setError('')
    try {
      const {code} = await authorizeDesktop(request.redirect, request.challenge)
      if (!code) throw new DisplayError('未获取到桌面授权码')
      const callback = new URL(request.callback)
      callback.search = new URLSearchParams({code, state: request.state}).toString()
      location.assign(callback)
    } catch (reason) { setError(errorMessage(reason)); setBusy(false) }
  }

  function cancel() {
    if (!request) return
    const callback = new URL(request.callback)
    callback.search = new URLSearchParams({error: 'access_denied', state: request.state}).toString()
    location.assign(callback)
  }

  return <main className="login"><section className="login-card" aria-busy={busy}>
    {mark}
    <h1>登录 Clara Desktop</h1>
    {request ? <>
      <p className="subtle account-nostr-pubkey">{identity}</p>
      {error && <div role="alert" className="error">{error}</div>}
      <button type="button" className="primary" disabled={busy} onClick={() => void confirm()}>{busy ? '正在授权…' : '授权登录'}</button>
      <button type="button" className="plain" disabled={busy} onClick={cancel}>取消</button>
    </> : <>
      <p role="alert" className="error">授权链接无效，请在 Clara Desktop 重新发起登录。</p>
      <a className="chip" href={appPages.home}>返回 Clara</a>
    </>}
  </section></main>
}

export function DesktopLogin({onLogin, notice, mark}: {onLogin: () => void; notice?: string; mark: React.ReactNode}) {
  const [instance, setInstance] = useState('')
  const [waiting, setWaiting] = useState(false)
  const [starting, setStarting] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    void nativeRequest<DesktopStatus>('status', {}, controller.signal).then(status => {
      if (controller.signal.aborted) return
      setInstance(current => current || status.instance)
      if (status.connecting) setWaiting(true)
      else if (status.loginError) setError(reasonMessage(status.loginError) ?? '无法完成桌面登录')
    }).catch(reason => { if (!controller.signal.aborted) setError(errorMessage(reason)) })
    return () => controller.abort()
  }, [])

  useEffect(() => {
    if (!waiting) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function poll() {
      try {
        const status = await nativeRequest<DesktopStatus>('status', {}, controller.signal)
        if (controller.signal.aborted) return
        if (status.connecting) {
          timer = setTimeout(() => void poll(), 750)
        } else if (status.authenticated) {
          onLogin()
        } else {
          setWaiting(false)
          setError(reasonMessage(status.loginError ?? '') ?? '登录已结束，请重试')
        }
      } catch (reason) {
        if (!controller.signal.aborted) { setWaiting(false); setError(errorMessage(reason)) }
      }
    }
    timer = setTimeout(() => void poll(), 750)
    return () => { controller.abort(); clearTimeout(timer) }
  }, [waiting, onLogin])

  async function login(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (starting) return
    setStarting(true)
    setError('')
    try {
      await nativeRequest('login', {instance: instance.trim()})
      setWaiting(true)
    } catch (reason) { setError(errorMessage(reason)) }
    finally { setStarting(false) }
  }

  return <main className="login">
    <form className="login-card" onSubmit={event => void login(event)} aria-busy={starting}>
      {mark}
      <h1>Clara Desktop</h1>
      <label>Clara Cloud 地址<input type="url" required value={instance} onChange={event => setInstance(event.target.value)} autoComplete="url" /></label>
      {(error || notice) && <div role="alert" className="error">{error || notice}</div>}
      {waiting && <p role="status">请在浏览器完成授权</p>}
      <button className="primary" disabled={starting}>{waiting ? '重新打开浏览器' : '在浏览器登录'}</button>
    </form>
  </main>
}
