import { useRef, useState, type ReactNode, type RefObject } from 'react'
import { api } from '../../../shared/api/api'
import { errorMessage, errorReason } from '../../../shared/errors/errors'
import { Dialog } from '../../../shared/ui/dialog'
import { passkeyError } from '../../auth/account-security-auth'

export function useSecurityRequest(expired?: () => void) {
  const active = useRef(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function run(action: () => Promise<void>) {
    if (active.current) return
    active.current = true
    setBusy(true)
    setError('')
    try {
      await action()
    } catch (reason) {
      if (expired && errorReason(reason) === 'security_verification_required') {
        expired()
      } else {
        setError(passkeyError(reason) ?? (errorMessage(reason) || '操作已取消，请重试'))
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
        <button type="button" className="chip" disabled={request.busy} onClick={close}>取消</button>
        <button className="primary" disabled={request.busy}>{request.busy ? '处理中…' : primary}</button>
      </div>
    </form>
  </Dialog>
}

export function PasswordForm({adding, close, complete, request}: {
  adding?: boolean; close: () => void; complete: () => void; request: ReturnType<typeof useSecurityRequest>
}) {
  const firstField = useRef<HTMLInputElement>(null)
  const title = adding ? '添加密码' : '更改密码'
  return <SecurityForm title={title} description="保存后，其他登录会话将退出。" initialFocus={firstField} close={close}
    primary={title} request={request} submit={async data => {
      await api.changePassword({oldPassword: adding ? '' : String(data.get('old')), newPassword: String(data.get('new'))})
      complete()
    }}>
    {!adding && <label>当前密码<input ref={firstField} name="old" type="password" autoComplete="current-password" disabled={request.busy} required /></label>}
    <label>新密码<input ref={adding ? firstField : undefined} name="new" type="password" autoComplete="new-password" minLength={10} disabled={request.busy} required /></label>
  </SecurityForm>
}
