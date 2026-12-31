import { webTimeouts } from '../../../../web/src/shared/api/timeouts'
import { rich, t, type PlainTag } from '../../../../web/src/shared/i18n'
import { Code, ConnectError } from '@connectrpc/connect'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { BeginEmailChangeResponse, GetAccountSecurityResponse } from '../../../../web/src/rpc/cloud/v1/account_security_pb'
import type { Account } from '../../../../web/src/rpc/cloud/v1/accounts_pb'
import { api } from '../../../../web/src/shared/api/api'
import { DisplayError, errorReason } from '../../../../web/src/shared/errors/errors'
import { formatAccountTime, shortDateTime } from '../../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { AuthenticatorCodeDialog, AuthenticatorSetupDialog, RecoveryCodesDialog } from '@clara/account/web/account-mfa'
import { openOIDC, registerPasskey, type SecurityTask } from '@clara/account/web/account-security-auth'
import { NostrDialog, nostrSecurity, unlinkNostr } from '@clara/account/web/nostr-auth'
import { PasswordForm, SecurityForm, useSecurityRequest } from './security-form'
import { VerifyIdentity } from './verify-identity'

export function ChangePasswordDialog({close, complete}: {close: () => void; complete: () => void}) {
  const request = useSecurityRequest()
  return <PasswordForm close={close} complete={complete} request={request} />
}

export function SecurityTaskDialog({account, security, task, close, complete, refreshVerification, sessionEnded}: {
  account: Account; security: GetAccountSecurityResponse; task: SecurityTask; close: () => void
  complete: (message: PlainTag, account?: Account) => void; refreshVerification: () => void; sessionEnded: (revoked?: boolean) => Promise<void>
}) {
  const {timezone} = usePreferences()
  const [verified, setVerified] = useState(security.recentlyVerified)
  const request = useSecurityRequest(() => setVerified(false))
  const passkey = task.kind === 'passkey-rename' || task.kind === 'passkey-remove'
    ? security.passkeys.find(item => item.id === task.id) : undefined
  const [name, setName] = useState(passkey?.name ?? t('settings.passkey'))
  const field = useRef<HTMLInputElement>(null)
  const cancel = useRef<HTMLButtonElement>(null)
  const [address, setAddress] = useState('')
  const [verification, setVerification] = useState<BeginEmailChangeResponse>()
  const [recoveryCodes, setRecoveryCodes] = useState<string[]>()
  const [now, setNow] = useState(() => Date.now())
  const code = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (!verification || Number(verification.retryAt) <= now) return
    const timer = setTimeout(() => setNow(Date.now()), 1000)
    return () => clearTimeout(timer)
  }, [now, verification])
  useLayoutEffect(() => {
    if (verification && !request.busy) code.current?.focus({preventScroll: true})
  }, [verification, request.busy])

  if (!verified) return <VerifyIdentity accountID={account.id} security={security} task={task} close={close} complete={() => {
    setVerified(true)
    refreshVerification()
  }} />

  if (task.kind === 'password-add') return <PasswordForm adding close={close} request={request}
    complete={() => complete('settings.passwordAdded')} />

  if (recoveryCodes) return <RecoveryCodesDialog codes={recoveryCodes}
    close={() => complete(task.kind === 'authenticator-setup' ? 'settings.authEnabled' : 'settings.codesUpdated')} />

  if (task.kind === 'authenticator-setup') return <AuthenticatorSetupDialog close={close} confirmed={setRecoveryCodes}
    reverify={() => setVerified(false)} />

  if (task.kind === 'authenticator-disable' || task.kind === 'authenticator-recovery-codes') {
    const disabling = task.kind === 'authenticator-disable'
    return <AuthenticatorCodeDialog title={disabling ? t('settings.activity.authenticatorDisable') : t('settings.activity.codes')} close={close}
      description={disabling ? t('settings.disableWarning') : t('settings.codesWarning')}
      primary={disabling ? t('settings.disableAuthenticator') : t('settings.regenerate')} submit={async code => {
        try {
          if (disabling) {
            await api.disableAuthenticator({code})
            complete('settings.authDisabled')
          } else {
            const result = await api.regenerateAuthenticatorRecoveryCodes({code})
            setRecoveryCodes(result.recoveryCodes)
          }
        } catch (reason) {
          if (errorReason(reason) === 'security_verification_required') setVerified(false)
          else throw reason
        }
      }} />
  }

  if (task.kind === 'delete-account') {
    return <Dialog title={t('settings.deleteAccount')} description={t('settings.deleteWarning')} className="account-security-dialog confirmation-dialog"
      initialFocus={cancel} close={close} closeDisabled={request.busy}>
      {request.error && <p className="error dialog-confirmation-content" role="alert">{request.error}</p>}
      <div className="dialog-actions">
        <button ref={cancel} type="button" className="chip" onClick={close} disabled={request.busy}>{t('common.cancel')}</button>
        <button type="button" className="chip danger" disabled={request.busy} onClick={() => void request.run(async () => {
          await api.deleteOwnAccount({})
          await sessionEnded(true)
        })}>{request.busy ? t('settings.deleting') : t('settings.deleteAccount')}</button>
      </div>
    </Dialog>
  }

  if (task.kind === 'email') {
    const changing = !!account.email
    const wait = verification ? Math.max(0, Math.ceil((Number(verification.retryAt) - now) / 1000)) : 0
    async function sendCode() {
      const result = await api.beginEmailChange({email: address})
      if (code.current) code.current.value = ''
      setNow(Date.now())
      setVerification(result)
    }
    return <SecurityForm title={changing ? t('settings.activity.email') : t('settings.addEmail')} initialFocus={field} close={close} request={request}
      description={verification || !changing ? undefined : t('settings.changeWarning')}
      primary={verification ? (changing ? t('settings.confirmChange') : t('settings.confirmAdd')) : t('settings.sendCode')} submit={async data => {
        if (!verification) return sendCode()
        const result = await api.confirmEmailChange({id: verification.id, code: String(data.get('code')).trim()})
        if (!result.account) throw new DisplayError(() => t('settings.refreshFailed'))
        complete(changing ? 'settings.emailUpdated' : 'settings.emailAdded', result.account)
      }}>
      {verification ? <>
        <p className="account-security-description">{rich('settings.codeSent', { email: <strong>{address}</strong>, time: formatAccountTime(verification.expiresAt, timezone, shortDateTime) })}</p>
        <label>{t('auth.verificationCode')}<input ref={code} name="code" inputMode="numeric" autoComplete="one-time-code" disabled={request.busy} required pattern="[0-9]{6}" maxLength={6} /></label>
        <button type="button" className="plain account-resend" disabled={request.busy || wait > 0} onClick={() => void request.run(sendCode)}>
          {wait ? t('settings.resendIn', { count: wait }) : t('settings.resend')}
        </button>
      </> : <label>{t('settings.newEmail')}<input ref={field} type="email" autoComplete="email" value={address} disabled={request.busy} required maxLength={254}
        onChange={event => setAddress(event.target.value)} /></label>}
    </SecurityForm>
  }

  if (task.kind === 'passkey-add' || task.kind === 'passkey-rename') {
    const adding = task.kind === 'passkey-add'
    return <SecurityForm title={adding ? t('settings.activity.passkeyAdd') : t('settings.activity.passkeyRename')} initialFocus={field} close={close}
      request={request} primary={adding ? t('settings.newPasskey') : t('settings.saveName')} submit={async () => {
        if (task.kind === 'passkey-add') await registerPasskey(name.trim())
        else await api.renamePasskey({id: task.id, name: name.trim()})
        complete(adding ? 'settings.passkeyAdded' : 'settings.passkeyRenamed')
      }}>
      <label>{t('common.name')}<input ref={field} name="name" value={name} maxLength={80} required disabled={request.busy} onChange={event => setName(event.target.value)} /></label>
    </SecurityForm>
  }

  if (task.kind === 'oidc-link') {
    return <SecurityForm title={t('settings.linkProvider', { provider: task.provider })} close={close}
      request={request} primary={t('settings.continueLink')} submit={async () => {
        const {authorizationUrl} = await api.beginOIDCLink({provider: task.provider})
        openOIDC(authorizationUrl)
      }} />
  }

  if (task.kind === 'nostr-link') {
    return <NostrDialog title={t('settings.activity.nostrLink')} primary={t('settings.link')} close={close} action={async request => {
      try {
        await nostrSecurity('link', request)
      } catch (reason) {
        if (errorReason(reason) !== 'security_verification_required') throw reason
        setVerified(false)
        return
      }
      const result = await api.getAccount({}, {signal: request.signal, timeoutMs: webTimeouts.http_timeout})
      complete('settings.nostrLinked', result.account)
    }} />
  }

  if (task.kind === 'nostr-unlink') {
    return <Dialog title={t('settings.activity.nostrUnlink')} className="account-security-dialog confirmation-dialog" initialFocus={cancel}
      close={close} closeDisabled={request.busy}>
      <div className="dialog-confirmation-content">
        <p>{t('settings.nostrWarning')}</p>
        {request.error && <p className="error" role="alert">{request.error}</p>}
        <div className="dialog-actions">
          <button ref={cancel} type="button" className="chip" onClick={close} disabled={request.busy}>{t('common.cancel')}</button>
          <button type="button" className="chip danger" disabled={request.busy} onClick={() => void request.run(async () => {
            await unlinkNostr()
            try {
              const result = await api.getAccount({}, {timeoutMs: webTimeouts.http_timeout})
              complete('settings.nostrUnlinked', result.account)
            } catch (reason) {
              if (ConnectError.from(reason).code !== Code.Unauthenticated) throw reason
              await sessionEnded()
            }
          })}>{request.busy ? t('common.processing') : t('settings.unlink')}</button>
        </div>
      </div>
    </Dialog>
  }

  const removingPasskey = task.kind === 'passkey-remove'
  const identity = security.oidcIdentities.find(item => item.id === task.id)
  const nameToRemove = removingPasskey ? passkey?.name : identity?.provider || identity?.issuer
  const title = removingPasskey ? t('settings.activity.passkeyRemove') : t('settings.activity.unlink')
  return <Dialog title={title} className="account-security-dialog confirmation-dialog" initialFocus={cancel} close={close} closeDisabled={request.busy}>
    <div className="dialog-confirmation-content">
      <p>{t('settings.removeWarning', { method: nameToRemove ? t('common.quotedName', { name: nameToRemove }) : t('settings.thisMethod') })}</p>
      {request.error && <p className="error" role="alert">{request.error}</p>}
      <div className="dialog-actions">
        <button ref={cancel} type="button" className="chip" onClick={close} disabled={request.busy}>{t('common.cancel')}</button>
        <button type="button" className="chip danger" disabled={request.busy} onClick={() => void request.run(async () => {
          if (removingPasskey) await api.removePasskey({id: task.id})
          else await api.removeOIDCIdentity({id: task.id})
          complete(removingPasskey ? 'settings.passkeyRemoved' : 'settings.providerUnlinked')
        })}>{request.busy ? t('common.processing') : removingPasskey ? t('settings.activity.passkeyRemove') : t('settings.unlink')}</button>
      </div>
    </div>
  </Dialog>
}
