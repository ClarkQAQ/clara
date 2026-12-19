import { useEffect, useRef, useState } from 'react'
import type { Account } from '../../../rpc/cloud/v1/accounts_pb'
import { api } from '../../../shared/api/api'
import { usePanel } from '../../../shared/ui/forms/panels'
import type { SecurityReturn, SecurityTask } from '../../auth/account-security-auth'

export type AccountActions = {
  account: Account
  updateAccount: (account: Account) => void
  revokeCurrent: (revoked?: boolean) => Promise<void>
  securityReturn?: SecurityReturn
  consumeSecurityReturn: () => void
}

const returnMessages: Record<SecurityReturn['status'], string> = {
  linked: '第三方登录已关联',
  'link-error': '未能关联第三方登录，请重试',
  'link-conflict': '此第三方身份存在关联冲突，请检查已有的关联',
  verified: '身份验证成功',
  'verify-error': '第三方身份验证失败，请重试',
}

export function useSecurityActions({account, updateAccount, securityReturn, consumeSecurityReturn}: AccountActions) {
  const security = usePanel(signal => api.getAccountSecurity({}, {signal}), account.id)
  const [task, setTask] = useState<SecurityTask | undefined>(() => securityReturn?.pending?.accountID === account.id ? securityReturn.pending.task : undefined)
  const [notice, setNotice] = useState(() => securityReturn ? returnMessages[securityReturn.status] : '')
  const [noticeError, setNoticeError] = useState(() => !!securityReturn && !['linked', 'verified'].includes(securityReturn.status))
  const trigger = useRef<HTMLButtonElement>(null)
  const methods = security.data

  useEffect(() => {
    if (securityReturn) consumeSecurityReturn()
  }, [consumeSecurityReturn, securityReturn])

  function openTask(next: SecurityTask, source: HTMLButtonElement) {
    trigger.current = source
    setTask(next)
  }

  function closeTask() {
    setTask(undefined)
    const button = trigger.current
    trigger.current = null
    requestAnimationFrame(() => {
      if (button?.isConnected && !button.disabled) button.focus({preventScroll: true})
      else document.querySelector<HTMLElement>('.settings-content h1')?.focus({preventScroll: true})
    })
  }

  function complete(message: string, value?: Account) {
    if (value) updateAccount(value)
    setNotice(message)
    setNoticeError(false)
    if (task) {
      if (task.kind === 'passkey-remove' || task.kind === 'oidc-remove' || task.kind === 'nostr-unlink') trigger.current = null
      closeTask()
    }
    void security.refresh(true)
  }

  return {security, methods, task, notice, noticeError, openTask, closeTask, complete}
}

export function SecurityNotice({notice, error}: {notice: string; error: boolean}) {
  return notice && <p className={error ? 'error account-security-notice' : 'account-security-notice'}
    role={error ? 'alert' : 'status'}>{notice}</p>
}
