import { useRef, useState } from 'react'
import type { GetAccountSecurityResponse } from '../../../rpc/cloud/v1/account_security_pb'
import { api } from '../../../shared/api/api'
import { Dialog } from '../../../shared/ui/dialog'
import { assertPasskey, openOIDC, supportsPasskeys, type SecurityTask } from '../../auth/account-security-auth'
import { NostrDialog, nostrSecurity } from '../../auth/nostr-auth'
import { useSecurityRequest } from './security-form'

export function VerifyIdentity({accountID, security, task, close, complete}: {
  accountID: string; security: GetAccountSecurityResponse; task: SecurityTask; close: () => void; complete: () => void
}) {
  const request = useSecurityRequest()
  const password = useRef<HTMLInputElement>(null)
  const [nostr, setNostr] = useState(false)
  const canUsePasskey = security.passkeysEnabled && security.passkeys.length > 0 && supportsPasskeys(security.passkeyOrigin)
  const canUseNostr = security.nostrEnabled && !!security.nostrPubkey
  const linkedIssuers = new Set(security.oidcIdentities.filter(item => item.available).map(item => item.issuer))
  const providers = security.oidcProviders.filter(item => linkedIssuers.has(item.issuer))
  if (nostr) return <NostrDialog title="使用 Nostr 验证" primary="验证" close={() => setNostr(false)} action={async request => {
    await nostrSecurity('reauth', request)
    request.signal.throwIfAborted()
    complete()
  }} />
  return <Dialog title="验证身份" className="account-security-dialog"
    initialFocus={password} close={close} closeDisabled={request.busy}>
    <div className="account-verification-methods">
      {security.hasPassword && <form className="work-form" onSubmit={event => {
        event.preventDefault()
        const candidate = String(new FormData(event.currentTarget).get('password'))
        void request.run(async () => {
          await api.verifySecurityPassword({password: candidate})
          complete()
        })
      }}>
        <label>当前密码<input ref={password} name="password" type="password" autoComplete="current-password" disabled={request.busy} required /></label>
        <button className="primary" disabled={request.busy}>验证密码</button>
      </form>}
      {canUsePasskey && <button className="chip" disabled={request.busy} onClick={() => void request.run(async () => {
        await api.finishPasskeyReauth(await assertPasskey('reauth'))
        complete()
      })}>使用通行密钥验证</button>}
      {providers.map(({name}) => <button className="chip" key={name} disabled={request.busy} onClick={() => void request.run(async () => {
        const {authorizationUrl} = await api.beginOIDCReauth({provider: name})
        openOIDC(authorizationUrl, {accountID, task})
      })}>通过 {name} 验证</button>)}
      {canUseNostr && <button className="chip" disabled={request.busy} onClick={() => setNostr(true)}>使用 Nostr 验证</button>}
      {!security.hasPassword && !canUsePasskey && !canUseNostr && providers.length === 0 && <p className="subtle">当前浏览器没有可用于验证的登录方式。</p>}
      {request.busy && <p className="subtle" role="status">正在验证…</p>}
      {request.error && <p className="error" role="alert">{request.error}</p>}
    </div>
  </Dialog>
}
