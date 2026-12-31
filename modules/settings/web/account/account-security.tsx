import { t } from '../../../../web/src/shared/i18n'
import { useEffectEvent, useLayoutEffect, useRef, useState } from 'react'
import { PanelStatus } from '../../../../web/src/shared/ui/forms/panels'
import { SettingRow, SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { ChevronRightIcon } from '../../../../web/src/shared/ui/openai-icons'
import { passwordSettingsAction, type SettingsSection } from '../settings-route'
import { ChangePasswordDialog, SecurityTaskDialog } from './account-security-dialogs'
import { ModelAPIKeySettings } from './model-api-key-settings'
import { NostrSettings, OIDCSettings, PasskeySettings } from './sign-in-methods'
import { SecurityNotice, useSecurityActions, type AccountActions } from './use-security-actions'

function SecurityLink({label, to, open}: {label: string; to: SettingsSection; open: (section: SettingsSection) => void}) {
  return <button type="button" className="setting-row settings-row account-security-link" onClick={() => open(to)}>
    <span className="settings-row-text"><span>{label}</span></span>
    <ChevronRightIcon aria-hidden="true" />
  </button>
}

export function AccountSecurity(props: AccountActions & {
  open: (section: SettingsSection) => void
  section: 'security' | 'securityPassword' | 'securityPasskeys'
}) {
  const {account, revokeCurrent, open, section} = props
  const {security, methods, task, notice, noticeError, openTask, closeTask, complete} = useSecurityActions(props)
  const [password, setPassword] = useState(false)
  const changePassword = useRef<HTMLButtonElement>(null)
  const passwordAction = passwordSettingsAction(account.email, methods)

  function openPassword() {
    if (passwordAction === 'change') setPassword(true)
    else if (passwordAction === 'add' && changePassword.current) openTask({kind: 'password-add'}, changePassword.current)
  }

  function closePassword() {
    setPassword(false)
    requestAnimationFrame(() => changePassword.current?.focus({preventScroll: true}))
  }

  const handlePasswordLink = useEffectEvent(() => {
    openPassword()
    open('security')
  })
  useLayoutEffect(() => {
    if (section === 'securityPassword' && methods) handlePasswordLink()
  }, [section, methods])

  return <div className="account-settings">
    <SecurityNotice notice={notice} error={noticeError} />
    <PanelStatus busy={security.busy} error={security.error} refresh={() => void security.refresh()} />
    {section === 'securityPasskeys' ? methods && <PasskeySettings methods={methods} choose={openTask} /> : <>
      <SettingsGroup title={t('settings.methods')}>
        <SecurityLink label={t('settings.passkey')} to="securityPasskeys" open={open} />
        {methods && <SettingRow label={t('auth.password')}
          description={methods.hasPassword ? undefined : account.email ? t('settings.notSet') : t('settings.emailFirst')}>
          <button ref={changePassword} type="button" className="chip" disabled={!passwordAction}
            onClick={openPassword}>{methods.hasPassword ? t('settings.activity.password') : t('settings.addPassword')}</button>
        </SettingRow>}
      </SettingsGroup>
      {methods && <>
        {!methods.allowChanges && <p className="subtle account-security-notice">{t('settings.readOnly')}</p>}
        <NostrSettings methods={methods} choose={openTask} />
        <OIDCSettings methods={methods} choose={openTask} />
        <SettingsGroup title={t('auth.twoStep')}>
          <SettingRow label={t('settings.authenticator')}>
            <StatusLabel tone={methods.authenticatorEnabled ? 'success' : 'neutral'}>{methods.authenticatorEnabled ? t('settings.enabled') : t('settings.disabled')}</StatusLabel>
            {methods.allowChanges && (methods.authenticatorEnabled
              ? <button type="button" className="chip danger" onClick={event => openTask({kind: 'authenticator-disable'}, event.currentTarget)}>{t('common.close')}</button>
              : <button type="button" className="chip" onClick={event => openTask({kind: 'authenticator-setup'}, event.currentTarget)}>{t('app.settings')}</button>)}
          </SettingRow>
          {methods.authenticatorEnabled && methods.allowChanges && <SettingRow label={t('auth.recoveryCode')}>
            <button type="button" className="chip" onClick={event => openTask({kind: 'authenticator-recovery-codes'}, event.currentTarget)}>{t('settings.regenerate')}</button>
          </SettingRow>}
        </SettingsGroup>
      </>}
      <SettingsGroup title={t('settings.sessions')}>
        <SecurityLink label={t('settings.active')} to="securitySessions" open={open} />
        <SecurityLink label={t('settings.history')} to="securityHistory" open={open} />
      </SettingsGroup>
      <ModelAPIKeySettings key={account.id} />
    </>}
    {password && <ChangePasswordDialog close={closePassword} complete={() => {
      closePassword()
      complete('settings.passwordUpdated')
    }} />}
    {task && methods?.allowChanges && <SecurityTaskDialog account={account} security={methods} task={task}
      close={closeTask} complete={complete} refreshVerification={() => void security.refresh(true)} sessionEnded={revokeCurrent} />}
  </div>
}
