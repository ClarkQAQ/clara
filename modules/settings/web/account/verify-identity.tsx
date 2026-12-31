import { t } from '../../../../web/src/shared/i18n'
import { useRef, useState } from 'react'
import type { GetAccountSecurityResponse } from '../../../../web/src/rpc/cloud/v1/account_security_pb'
import { api } from '../../../../web/src/shared/api/api'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { assertPasskey, openOIDC, supportsPasskeys, type SecurityTask } from '@clara/account/web/account-security-auth'
import { NostrDialog, nostrSecurity } from '@clara/account/web/nostr-auth'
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
  if (nostr) return <NostrDialog title={t('settings.verifyNostr')} primary={t('settings.verify')} close={() => setNostr(false)} action={async request => {
    await nostrSecurity('reauth', request)
    request.signal.throwIfAborted()
    complete()
  }} />
  return <Dialog title={t('settings.verifyIdentity')} className="account-security-dialog"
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
        <label>{t('settings.currentPassword')}<input ref={password} name="password" type="password" autoComplete="current-password" disabled={request.busy} required /></label>
        <button className="primary" disabled={request.busy}>{t('settings.verifyPassword')}</button>
      </form>}
      {canUsePasskey && <button className="chip" disabled={request.busy} onClick={() => void request.run(async () => {
        await api.finishPasskeyReauth(await assertPasskey('reauth'))
        complete()
      })}>{t('settings.verifyPasskey')}</button>}
      {providers.map(({name}) => <button className="chip" key={name} disabled={request.busy} onClick={() => void request.run(async () => {
        const {authorizationUrl} = await api.beginOIDCReauth({provider: name})
        openOIDC(authorizationUrl, {accountID, task})
      })}>{t('settings.verifyProvider', { name })}</button>)}
      {canUseNostr && <button className="chip" disabled={request.busy} onClick={() => setNostr(true)}>{t('settings.verifyNostr')}</button>}
      {!security.hasPassword && !canUsePasskey && !canUseNostr && providers.length === 0 && <p className="subtle">{t('settings.noMethods')}</p>}
      {request.busy && <p className="subtle" role="status">{t('auth.verifying')}</p>}
      {request.error && <p className="error" role="alert">{request.error}</p>}
    </div>
  </Dialog>
}
