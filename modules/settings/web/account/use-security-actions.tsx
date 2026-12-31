import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t, type PlainTag } from '../../../../web/src/shared/i18n'
import { useEffect, useRef, useState } from 'react'
import type { Account } from '../../../../web/src/rpc/cloud/v1/accounts_pb'
import { api } from '../../../../web/src/shared/api/api'
import { usePanel } from '../../../../web/src/shared/ui/forms/panels'
import type { SecurityReturn, SecurityTask } from '@clara/account/web/account-security-auth'

export type AccountActions = {
  account: Account
  updateAccount: (account: Account) => void
  revokeCurrent: (revoked?: boolean) => Promise<void>
  securityReturn?: SecurityReturn
  consumeSecurityReturn: () => void
}

const returnMessages: Record<SecurityReturn['status'], PlainTag> = {
  linked: 'settings.providerLinked',
  'link-error': 'settings.linkFailed',
  'link-conflict': 'settings.linkConflict',
  verified: 'settings.verified',
  'verify-error': 'settings.verifyFailed',
}

export function useSecurityActions({account, updateAccount, securityReturn, consumeSecurityReturn}: AccountActions) {
  const security = usePanel(signal => api.getAccountSecurity({}, {signal}), account.id)
  const [task, setTask] = useState<SecurityTask | undefined>(() => securityReturn?.pending?.accountID === account.id ? securityReturn.pending.task : undefined)
  const [notice, setNotice] = useState<PlainTag | undefined>(() => securityReturn && returnMessages[securityReturn.status])
  const [noticeError, setNoticeError] = useState(() => !!securityReturn && !['linked', 'verified'].includes(securityReturn.status))
  const trigger = useRef<HTMLButtonElement>(null)
  const methods = security.data
  usePageChange(['security', 'profile'], () => void security.refresh(true))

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

  function complete(message: PlainTag, value?: Account) {
    if (value) updateAccount(value)
    setNotice(message)
    setNoticeError(false)
    if (task) {
      if (task.kind === 'passkey-remove' || task.kind === 'oidc-remove' || task.kind === 'nostr-unlink') trigger.current = null
      closeTask()
    }
    void security.refresh(true)
  }

  return {security, methods, task, notice: notice ? t(notice) : '', noticeError, openTask, closeTask, complete}
}

export function SecurityNotice({notice, error}: {notice: string; error: boolean}) {
  return notice && <p className={error ? 'error account-security-notice' : 'account-security-notice'}
    role={error ? 'alert' : 'status'}>{notice}</p>
}
