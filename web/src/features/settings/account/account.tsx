import { useRef, useState } from 'react'
import { api } from '../../../shared/api/api'
import { DisplayError, errorMessage } from '../../../shared/errors/errors'
import { Dialog } from '../../../shared/ui/dialog'
import { PanelStatus } from '../../../shared/ui/forms/panels'
import { SettingRow, SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { SecurityTaskDialog } from './account-security-dialogs'
import { SecurityNotice, useSecurityActions, type AccountActions } from './use-security-actions'
import './account-security.css'

function AccountNameDialog({account, close, updateAccount}: Pick<AccountActions, 'account' | 'updateAccount'> & {close: () => void}) {
  const field = useRef<HTMLInputElement>(null)
  const submitting = useRef(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function save(name: string) {
    if (submitting.current) return
    submitting.current = true
    setBusy(true)
    setError('')
    try {
      const result = await api.updateAccountName({displayName: name.trim()})
      if (!result.account) throw new DisplayError('无法读取更新后的账号')
      updateAccount(result.account)
      close()
    } catch (reason) { setError(errorMessage(reason)) }
    finally { submitting.current = false; setBusy(false) }
  }

  return <Dialog title="编辑姓名" close={close} closeDisabled={busy} initialFocus={field} className="account-security-dialog">
    <form className="work-form" onSubmit={event => {
      event.preventDefault()
      void save(String(new FormData(event.currentTarget).get('name')))
    }}>
      <label>姓名<input ref={field} name="name" autoComplete="name"
        placeholder={account.email.slice(0, Math.max(0, account.email.lastIndexOf('@')))}
        defaultValue={account.displayName} disabled={busy} /></label>
      {error && <p className="error" role="alert">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy}>{busy ? '正在保存…' : '保存'}</button>
      </div>
    </form>
  </Dialog>
}

export function AccountDetails(props: AccountActions & {subscriptionName?: string; plans: () => void}) {
  const {account, subscriptionName, updateAccount, revokeCurrent} = props
  const {security, methods, task, notice, noticeError, openTask, closeTask, complete} = useSecurityActions(props)
  const [editing, setEditing] = useState(false)
  const editName = useRef<HTMLButtonElement>(null)
  const closeName = () => {
    setEditing(false)
    requestAnimationFrame(() => editName.current?.focus({preventScroll: true}))
  }

  return <div className="account-settings">
    <p className="account-page-description">管理账号的个人信息与套餐。</p>
    <SecurityNotice notice={notice} error={noticeError} />
    <SettingsGroup title="详细信息" className="account-details">
      <SettingRow label="姓名">
        <span className="account-profile-value">{account.effectiveDisplayName || account.displayName.trim() || '未设置'}</span>
        <button ref={editName} type="button" className="chip" onClick={() => setEditing(true)}>编辑</button>
      </SettingRow>
      <SettingRow label="电子邮箱">
        <span className="account-profile-value">{account.email || '未绑定'}</span>
        {methods?.emailChangeEnabled && <button type="button" className="chip" disabled={!methods.allowChanges}
          onClick={event => openTask({kind: 'email'}, event.currentTarget)}>{account.email ? '更换邮箱' : '添加邮箱'}</button>}
      </SettingRow>
      <SettingRow label="套餐">{subscriptionName || '未订阅'}<button type="button" className="chip" onClick={props.plans}>管理</button></SettingRow>
    </SettingsGroup>
    <SettingsGroup>
      <PanelStatus busy={false} error={security.error} refresh={() => void security.refresh()} />
      <SettingRow label="删除账号" description="永久删除此账号及相关数据。">
        <button type="button" className="chip danger" disabled={!methods?.allowChanges}
          onClick={event => openTask({kind: 'delete-account'}, event.currentTarget)}>删除账号</button>
      </SettingRow>
    </SettingsGroup>
    {editing && <AccountNameDialog account={account} updateAccount={updateAccount} close={closeName} />}
    {task && methods?.allowChanges && <SecurityTaskDialog account={account} security={methods} task={task}
      close={closeTask} complete={complete} refreshVerification={() => void security.refresh(true)} sessionEnded={revokeCurrent} />}
  </div>
}
