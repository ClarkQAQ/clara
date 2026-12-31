import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { t } from '../../../../web/src/shared/i18n'
import { useRef, useState } from 'react'
import { api } from '../../../../web/src/shared/api/api'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { accountName, defaultAccountName } from '@clara/account/web/account-identity'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { PanelStatus } from '../../../../web/src/shared/ui/forms/panels'
import { SettingRow, SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { SecurityTaskDialog } from './account-security-dialogs'
import { SecurityNotice, useSecurityActions, type AccountActions } from './use-security-actions'
import './account-security.css'

function AccountNameDialog({account, close, updateAccount}: Pick<AccountActions, 'account' | 'updateAccount'> & {close: () => void}) {
  const field = useRef<HTMLInputElement>(null)
  const submitting = useRef(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useErrorMessage()

  async function save(name: string) {
    if (submitting.current) return
    submitting.current = true
    setBusy(true)
    setError(undefined)
    try {
      const result = await api.updateAccountName({displayName: name.trim()})
      if (!result.account) throw new DisplayError(() => t('settings.refreshFailed'))
      updateAccount(result.account)
      close()
    } catch (reason) { setError(reason) }
    finally { submitting.current = false; setBusy(false) }
  }

  return <Dialog title={t('settings.editName')} close={close} closeDisabled={busy} initialFocus={field} className="account-security-dialog">
    <form className="work-form" onSubmit={event => {
      event.preventDefault()
      void save(String(new FormData(event.currentTarget).get('name')))
    }}>
      <label>{t('settings.name')}<input ref={field} name="name" autoComplete="name"
        placeholder={defaultAccountName(account)}
        defaultValue={account.displayName} disabled={busy} /></label>
      {error && <p className="error" role="alert">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={busy}>{busy ? t('common.saving') : t('common.save')}</button>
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
    <p className="account-page-description">{t('settings.accountDescription')}</p>
    <SecurityNotice notice={notice} error={noticeError} />
    <SettingsGroup title={t('settings.details')} className="account-details">
      <SettingRow label={t('settings.name')}>
        <span className="account-profile-value">{accountName(account)}</span>
        <button ref={editName} type="button" className="chip" onClick={() => setEditing(true)}>{t('common.edit')}</button>
      </SettingRow>
      <SettingRow label={t('settings.email')}>
        <span className="account-profile-value">{account.email || t('settings.notLinked')}</span>
        {methods?.emailChangeEnabled && <button type="button" className="chip" disabled={!methods.allowChanges}
          onClick={event => openTask({kind: 'email'}, event.currentTarget)}>{account.email ? t('settings.activity.email') : t('settings.addEmail')}</button>}
      </SettingRow>
      <SettingRow label={t('settings.plan')}>{subscriptionName || t('settings.noPlan')}<button type="button" className="chip" onClick={props.plans}>{t('app.manage')}</button></SettingRow>
    </SettingsGroup>
    <SettingsGroup>
      <PanelStatus busy={false} error={security.error} refresh={() => void security.refresh()} />
      <SettingRow label={t('settings.deleteAccount')} description={t('settings.deleteDescription')}>
        <button type="button" className="chip danger" disabled={!methods?.allowChanges}
          onClick={event => openTask({kind: 'delete-account'}, event.currentTarget)}>{t('settings.deleteAccount')}</button>
      </SettingRow>
    </SettingsGroup>
    {editing && <AccountNameDialog account={account} updateAccount={updateAccount} close={closeName} />}
    {task && methods?.allowChanges && <SecurityTaskDialog account={account} security={methods} task={task}
      close={closeTask} complete={complete} refreshVerification={() => void security.refresh(true)} sessionEnded={revokeCurrent} />}
  </div>
}
