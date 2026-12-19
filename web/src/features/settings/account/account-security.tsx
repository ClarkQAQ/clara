import { useEffectEvent, useLayoutEffect, useRef, useState } from 'react'
import { PanelStatus } from '../../../shared/ui/forms/panels'
import { SettingRow, SettingsGroup, StatusLabel } from '../../../shared/ui/forms/settings-components'
import { ChevronRightIcon } from '../../../shared/ui/openai-icons'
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
      <SettingsGroup title="登录方式">
        <SecurityLink label="通行密钥" to="securityPasskeys" open={open} />
        {methods && <SettingRow label="密码"
          description={methods.hasPassword ? undefined : account.email ? '尚未设置' : '请先在「账号」中添加电子邮箱'}>
          <button ref={changePassword} type="button" className="chip" disabled={!passwordAction}
            onClick={openPassword}>{methods.hasPassword ? '更改密码' : '添加密码'}</button>
        </SettingRow>}
      </SettingsGroup>
      {methods && <>
        {!methods.allowChanges && <p className="subtle account-security-notice">代登录会话中的登录方式为只读。</p>}
        <NostrSettings methods={methods} choose={openTask} />
        <OIDCSettings methods={methods} choose={openTask} />
        <SettingsGroup title="两步验证">
          <SettingRow label="身份验证器 App">
            <StatusLabel tone={methods.authenticatorEnabled ? 'success' : 'neutral'}>{methods.authenticatorEnabled ? '已启用' : '未启用'}</StatusLabel>
            {methods.allowChanges && (methods.authenticatorEnabled
              ? <button type="button" className="chip danger" onClick={event => openTask({kind: 'authenticator-disable'}, event.currentTarget)}>关闭</button>
              : <button type="button" className="chip" onClick={event => openTask({kind: 'authenticator-setup'}, event.currentTarget)}>设置</button>)}
          </SettingRow>
          {methods.authenticatorEnabled && methods.allowChanges && <SettingRow label="恢复码">
            <button type="button" className="chip" onClick={event => openTask({kind: 'authenticator-recovery-codes'}, event.currentTarget)}>重新生成</button>
          </SettingRow>}
        </SettingsGroup>
      </>}
      <SettingsGroup title="登录会话">
        <SecurityLink label="活动会话" to="securitySessions" open={open} />
        <SecurityLink label="安全历史记录" to="securityHistory" open={open} />
      </SettingsGroup>
      <ModelAPIKeySettings key={account.id} />
    </>}
    {password && <ChangePasswordDialog close={closePassword} complete={() => {
      closePassword()
      complete('密码已更新')
    }} />}
    {task && methods?.allowChanges && <SecurityTaskDialog account={account} security={methods} task={task}
      close={closeTask} complete={complete} refreshVerification={() => void security.refresh(true)} sessionEnded={revokeCurrent} />}
  </div>
}
