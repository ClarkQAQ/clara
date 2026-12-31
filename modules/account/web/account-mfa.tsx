import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { t } from '../../../web/src/shared/i18n'
import { useId, useRef, useState, type ReactNode } from 'react'
import { QRCodeSVG } from 'qrcode.react'
import { api } from '../../../web/src/shared/api/api'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { errorReason } from '../../../web/src/shared/errors/errors'
import { PanelStatus, usePanel } from '../../../web/src/shared/ui/forms/panels'

export function AuthenticatorCodeForm({className, primary, submit, cancel, cancelLabel = t('common.cancel'), allowRecovery = true, children, footer}: {
  className?: string; primary: string; submit: (code: string) => Promise<void>; cancel: () => void
  cancelLabel?: string; allowRecovery?: boolean; children?: ReactNode; footer?: ReactNode
}) {
  const field = useRef<HTMLInputElement>(null)
  const active = useRef(false)
  const [recovery, setRecovery] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useErrorMessage()

  async function confirm(code: string) {
    if (!code || active.current) return
    active.current = true
    setBusy(true)
    setError(undefined)
    try { await submit(code) }
    catch (reason) {
      setError(reason)
      field.current?.focus()
      field.current?.select()
    } finally {
      active.current = false
      setBusy(false)
    }
  }

  return <form className={className || 'work-form'} aria-busy={busy} onSubmit={event => {
    event.preventDefault()
    void confirm(String(new FormData(event.currentTarget).get('code')).trim())
  }}>
    {children}
    <label>{recovery ? t('auth.recoveryCode') : t('auth.verificationCode')}<input key={String(recovery)} ref={field} name="code" autoFocus required readOnly={busy}
      spellCheck={false} autoComplete={recovery ? 'off' : 'one-time-code'} inputMode={recovery ? 'text' : 'numeric'}
      pattern={recovery ? undefined : '[0-9]{6}'} maxLength={recovery ? 64 : 6} /></label>
    {error && <p className="error" role="alert">{error}</p>}
    {allowRecovery && <button type="button" className="plain account-authenticator-alternate" disabled={busy} onClick={() => {
      setRecovery(value => !value)
      setError(undefined)
    }}>{recovery ? t('auth.useCode') : t('auth.useRecovery')}</button>}
    <div className="dialog-actions">
      <button type="button" className="chip" disabled={busy} onClick={cancel}>{cancelLabel}</button>
      <button className="primary" disabled={busy}>{busy ? t('auth.verifying') : primary}</button>
    </div>
    {footer}
  </form>
}

export function AuthenticatorCodeDialog({title, description, primary, close, submit, allowRecovery}: {
  title: string; description?: string; primary: string; close: () => void; submit: (code: string) => Promise<void>; allowRecovery?: boolean
}) {
  const [busy, setBusy] = useState(false)
  return <Dialog title={title} description={description} close={close} closeDisabled={busy} className="account-security-dialog">
    <AuthenticatorCodeForm primary={primary} cancel={close} allowRecovery={allowRecovery} submit={async code => {
      setBusy(true)
      try { await submit(code) }
      finally { setBusy(false) }
    }} />
  </Dialog>
}

export function AuthenticatorSetupDialog({close, confirmed, reverify}: {
  close: () => void; confirmed: (codes: string[]) => void; reverify: () => void
}) {
  const result = usePanel(async signal => {
    try { return await api.beginAuthenticatorSetup({}, {signal}) }
    catch (reason) {
      if (!signal.aborted && errorReason(reason) === 'security_verification_required') reverify()
      throw reason
    }
  })
  const secret = useRef<HTMLInputElement>(null)
  const secretId = useId()
  const [copied, setCopied] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const setup = result.data
  return <Dialog title={t('auth.setupAuthenticator')} close={close} closeDisabled={submitting} className="account-security-dialog">
    <PanelStatus busy={result.busy} error={result.error} refresh={() => void result.refresh()} />
    {setup && <AuthenticatorCodeForm key={setup.id} primary={t('common.enable')} cancel={close} allowRecovery={false} submit={async code => {
      setSubmitting(true)
      try {
        const value = await api.confirmAuthenticatorSetup({id: setup.id, code})
        confirmed(value.recoveryCodes)
      } catch (reason) {
        const code = errorReason(reason)
        if (code === 'security_verification_required') reverify()
        else if (code === 'mfa_challenge_invalid' || code === 'mfa_attempts_exceeded') await result.refresh()
        throw reason
      } finally { setSubmitting(false) }
    }}>
      <p>{t('auth.scan')}</p>
      <div className="account-authenticator-qr"><QRCodeSVG value={setup.provisioningUri} size={168} title={t('auth.qrCode')} /></div>
      <div className="account-authenticator-secret"><label htmlFor={secretId}>{t('auth.setupKey')}</label><div className="account-authenticator-copy">
        <input id={secretId} ref={secret} readOnly value={setup.secret} autoComplete="off" spellCheck={false} onFocus={event => event.currentTarget.select()} />
        <button type="button" className="chip" onClick={() => void (async () => {
          try { await navigator.clipboard.writeText(setup.secret); setCopied(setup.secret) }
          catch { secret.current?.focus(); secret.current?.select() }
        })()}>{copied === setup.secret ? t('common.copied') : t('common.copy')}</button>
      </div></div>
    </AuthenticatorCodeForm>}
  </Dialog>
}

export function RecoveryCodesDialog({codes, close}: {codes: string[]; close: () => void}) {
  const field = useRef<HTMLTextAreaElement>(null)
  const [copied, setCopied] = useState(false)
  const value = codes.join('\n')
  return <Dialog title={t('auth.recoveryCode')} description={t('auth.recoveryHint')} close={close} className="account-security-dialog">
    <div className="work-form">
      <textarea className="account-recovery-codes" ref={field} aria-label={t('auth.recoveryCode')} readOnly spellCheck={false} rows={codes.length}
        value={value} onFocus={event => event.currentTarget.select()} />
      <div className="dialog-actions">
        <button type="button" className="chip" onClick={() => void (async () => {
          try { await navigator.clipboard.writeText(value); setCopied(true) }
          catch { field.current?.focus(); field.current?.select() }
        })()}>{copied ? t('common.copied') : t('auth.copyCodes')}</button>
        <button type="button" className="primary" onClick={close}>{t('app.done')}</button>
      </div>
    </div>
  </Dialog>
}
