import { useId, useRef, useState, type ReactNode } from 'react'
import { QRCodeSVG } from 'qrcode.react'
import { api } from '../../shared/api/api'
import { Dialog } from '../../shared/ui/dialog'
import { errorMessage, errorReason } from '../../shared/errors/errors'
import { PanelStatus, usePanel } from '../../shared/ui/forms/panels'

export function AuthenticatorCodeForm({className, primary, submit, cancel, cancelLabel = '取消', allowRecovery = true, children}: {
  className?: string; primary: string; submit: (code: string) => Promise<void>; cancel: () => void
  cancelLabel?: string; allowRecovery?: boolean; children?: ReactNode
}) {
  const field = useRef<HTMLInputElement>(null)
  const active = useRef(false)
  const [recovery, setRecovery] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function confirm(code: string) {
    if (!code || active.current) return
    active.current = true
    setBusy(true)
    setError('')
    try { await submit(code) }
    catch (reason) {
      setError(errorMessage(reason))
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
    <label>{recovery ? '恢复码' : '验证码'}<input key={String(recovery)} ref={field} name="code" autoFocus required readOnly={busy}
      spellCheck={false} autoComplete={recovery ? 'off' : 'one-time-code'} inputMode={recovery ? 'text' : 'numeric'}
      pattern={recovery ? undefined : '[0-9]{6}'} maxLength={recovery ? 64 : 6} /></label>
    {error && <p className="error" role="alert">{error}</p>}
    {allowRecovery && <button type="button" className="plain account-authenticator-alternate" disabled={busy} onClick={() => {
      setRecovery(value => !value)
      setError('')
    }}>{recovery ? '使用验证码' : '使用恢复码'}</button>}
    <div className="dialog-actions">
      <button type="button" className="chip" disabled={busy} onClick={cancel}>{cancelLabel}</button>
      <button className="primary" disabled={busy}>{busy ? '正在验证…' : primary}</button>
    </div>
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
  return <Dialog title="设置身份验证器 App" close={close} closeDisabled={submitting} className="account-security-dialog">
    <PanelStatus busy={result.busy} error={result.error} refresh={() => void result.refresh()} />
    {setup && <AuthenticatorCodeForm key={setup.id} primary="启用" cancel={close} allowRecovery={false} submit={async code => {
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
      <p>用身份验证器 App 扫描二维码，或手动输入设置密钥。</p>
      <div className="account-authenticator-qr"><QRCodeSVG value={setup.provisioningUri} size={168} title="身份验证器设置二维码" /></div>
      <div className="account-authenticator-secret"><label htmlFor={secretId}>设置密钥</label><div className="account-authenticator-copy">
        <input id={secretId} ref={secret} readOnly value={setup.secret} autoComplete="off" spellCheck={false} onFocus={event => event.currentTarget.select()} />
        <button type="button" className="chip" onClick={() => void (async () => {
          try { await navigator.clipboard.writeText(setup.secret); setCopied(setup.secret) }
          catch { secret.current?.focus(); secret.current?.select() }
        })()}>{copied === setup.secret ? '已复制' : '复制'}</button>
      </div></div>
    </AuthenticatorCodeForm>}
  </Dialog>
}

export function RecoveryCodesDialog({codes, close}: {codes: string[]; close: () => void}) {
  const field = useRef<HTMLTextAreaElement>(null)
  const [copied, setCopied] = useState(false)
  const value = codes.join('\n')
  return <Dialog title="恢复码" description="请保存这些恢复码。每个恢复码只能使用一次。" close={close} className="account-security-dialog">
    <div className="work-form">
      <textarea className="account-recovery-codes" ref={field} aria-label="恢复码" readOnly spellCheck={false} rows={codes.length}
        value={value} onFocus={event => event.currentTarget.select()} />
      <div className="dialog-actions">
        <button type="button" className="chip" onClick={() => void (async () => {
          try { await navigator.clipboard.writeText(value); setCopied(true) }
          catch { field.current?.focus(); field.current?.select() }
        })()}>{copied ? '已复制' : '复制恢复码'}</button>
        <button type="button" className="primary" onClick={close}>完成</button>
      </div>
    </div>
  </Dialog>
}
