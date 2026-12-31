import { t } from '../../../../web/src/shared/i18n'
import { useRef, useState, type ReactNode, type RefObject } from 'react'
import { api } from '../../../../web/src/shared/api/api'
import { errorMessage, errorReason } from '../../../../web/src/shared/errors/errors'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { passkeyError } from '@clara/account/web/account-security-auth'

export function useSecurityRequest(expired?: () => void) {
  const active = useRef(false)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<unknown>()
  const error = failure ? passkeyError(failure) ?? (errorMessage(failure) || t('settings.canceled')) : ''

  async function run(action: () => Promise<void>) {
    if (active.current) return
    active.current = true
    setBusy(true)
    setFailure(undefined)
    try {
      await action()
    } catch (reason) {
      if (expired && errorReason(reason) === 'security_verification_required') {
        expired()
      } else {
        setFailure(reason)
      }
    } finally {
      setBusy(false)
      active.current = false
    }
  }

  return {busy, error, run}
}

export function SecurityForm({title, description, initialFocus, close, submit, primary, children, request}: {
  title: string; description?: string; initialFocus?: RefObject<HTMLElement | null>; close: () => void
  submit: (data: FormData) => Promise<void>; primary: string; children?: ReactNode; request: ReturnType<typeof useSecurityRequest>
}) {
  return <Dialog title={title} description={description} className="account-security-dialog" initialFocus={initialFocus} close={close} closeDisabled={request.busy}>
    <form className="work-form" onSubmit={event => {
      event.preventDefault()
      const data = new FormData(event.currentTarget)
      void request.run(() => submit(data))
    }}>
      {children}
      {request.error && <p className="error" role="alert">{request.error}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={request.busy} onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={request.busy}>{request.busy ? t('common.processing') : primary}</button>
      </div>
    </form>
  </Dialog>
}

export function PasswordForm({adding, close, complete, request}: {
  adding?: boolean; close: () => void; complete: () => void; request: ReturnType<typeof useSecurityRequest>
}) {
  const firstField = useRef<HTMLInputElement>(null)
  const title = adding ? t('settings.addPassword') : t('settings.activity.password')
  return <SecurityForm title={title} description={t('settings.passwordWarning')} initialFocus={firstField} close={close}
    primary={title} request={request} submit={async data => {
      await api.changePassword({oldPassword: adding ? '' : String(data.get('old')), newPassword: String(data.get('new'))})
      complete()
    }}>
    {!adding && <label>{t('settings.currentPassword')}<input ref={firstField} name="old" type="password" autoComplete="current-password" disabled={request.busy} required /></label>}
    <label>{t('settings.newPassword')}<input ref={adding ? firstField : undefined} name="new" type="password" autoComplete="new-password" minLength={10} disabled={request.busy} required /></label>
  </SecurityForm>
}
