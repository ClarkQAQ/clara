import { fromJson } from '@bufbuild/protobuf'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { apiURL, authorizedRequest } from '../../shared/api/requests'
import { browserId } from '../../shared/api/browser-session'
import { Dialog } from '../../shared/ui/dialog'
import { DisplayError, checkHttpResponse, errorMessage } from '../../shared/errors/errors'
import { signNostrAuthorization, type NostrCredentials } from './nostr-signing'
import { LoginResponseSchema } from '../../rpc/cloud/v1/accounts_pb'

type NostrRequest = {
  credentials: NostrCredentials
  signal: AbortSignal
  authorize: (url: string) => void
  onSubmitting: () => void
}
type NostrSecurityAction = 'link' | 'reauth'

function requestSignal(signal: AbortSignal) {
  return AbortSignal.any([signal, AbortSignal.timeout(15_000)])
}

async function signedRequest(path: string, payload: {timezone: string; browser_id: string} | {challenge: string}, request: NostrRequest) {
  const {credentials, signal, authorize, onSubmitting} = request
  const url = apiURL('/nostr/' + path)
  const body = JSON.stringify(payload)
  const authorization = await signNostrAuthorization(url, body, credentials, signal, authorize)
  signal.throwIfAborted()
  onSubmitting()
  authorize('')
  const result = await fetch(url, {method: 'POST', body, signal: requestSignal(signal), redirect: 'error', credentials: 'omit',
    headers: {'Content-Type': 'application/json', Authorization: authorization}})
  return checkHttpResponse(result)
}

export async function nostrLogin(timezone: string, request: NostrRequest) {
  const result = await signedRequest('login', {timezone, browser_id: await browserId()}, request)
  return fromJson(LoginResponseSchema, await result.json(), {ignoreUnknownFields: true})
}

export async function nostrSecurity(action: NostrSecurityAction, request: NostrRequest) {
  const result = await authorizedRequest(apiURL(`/nostr/${action}/begin`), {method: 'POST', signal: requestSignal(request.signal)})
  const {challenge} = await checkHttpResponse(result).json()
  if (typeof challenge !== 'string' || !challenge) throw new DisplayError('无法开始 Nostr 验证，请重试')
  await signedRequest(action, {challenge}, request)
}

export async function unlinkNostr() {
  checkHttpResponse(await authorizedRequest(apiURL('/nostr/unlink'), {method: 'POST', signal: AbortSignal.timeout(15_000)}))
}

const methods = [
  ['extension', '浏览器扩展'], ['remote', '远程签名器'], ['private', '私钥'],
] as const

export function NostrDialog({title, primary, close, action}: {
  title: string; primary: string; close: () => void; action: (request: NostrRequest) => Promise<void>
}) {
  const [method, setMethod] = useState<NostrCredentials['method']>('extension')
  const [phase, setPhase] = useState<'signing' | 'submitting'>()
  const [error, setError] = useState('')
  const [authorization, setAuthorization] = useState('')
  const input = useRef<HTMLInputElement>(null)
  const pending = useRef<{controller: AbortController; submitting: boolean}>(null)
  const busy = !!phase
  useEffect(() => () => pending.current?.controller.abort(), [])
  useEffect(() => input.current?.focus(), [method])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending.current) return
    const controller = new AbortController()
    const operation = {controller, submitting: false}
    pending.current = operation
    const credentials = method === 'extension' ? {method} as const : {method, value: input.current?.value ?? ''}
    if (method === 'private' && input.current) input.current.value = ''
    setError('')
    setPhase('signing')
    try {
      await action({
        credentials, signal: controller.signal,
        authorize: url => {
          if (!controller.signal.aborted) setAuthorization(url)
        },
        onSubmitting: () => {
          operation.submitting = true
          setPhase('submitting')
          if (input.current) input.current.value = ''
        },
      })
    } catch (reason) {
      if (!controller.signal.aborted) setError(errorMessage(reason))
    } finally {
      if (pending.current === operation) {
        pending.current = null
        setPhase(undefined)
        setAuthorization('')
      }
    }
  }

  function dismiss() {
    if (pending.current?.submitting) return
    pending.current?.controller.abort()
    pending.current = null
    close()
  }

  return <Dialog title={title} className="account-security-dialog" close={dismiss} closeDisabled={phase === 'submitting'}>
    <form className="work-form" aria-busy={busy} onSubmit={event => void submit(event)}>
      <div className="segments" role="group" aria-label="Nostr 签名方式">
        {methods.map(([id, label]) => <button key={id} type="button" aria-pressed={id === method} disabled={busy}
          onClick={() => { setMethod(id); setError('') }}>{label}</button>)}
      </div>
      {method !== 'extension' && <label>{method === 'remote' ? '远程签名器连接链接' : 'Nostr 私钥'}
        <input key={method} ref={input} type="password" placeholder={method === 'remote' ? 'bunker://…' : 'nsec 或十六进制'}
          autoComplete="off" autoCapitalize="off" spellCheck={false} disabled={busy} required />
      </label>}
      {authorization && <a className="chip" href={authorization} target="_blank" rel="noopener noreferrer">打开远程签名器授权</a>}
      {error && <p className="error" role="alert">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={phase === 'submitting'} onClick={dismiss}>取消</button>
        <button className="primary" disabled={busy}>{busy ? '正在验证…' : primary}</button>
      </div>
    </form>
  </Dialog>
}
