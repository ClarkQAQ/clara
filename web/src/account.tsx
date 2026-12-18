import { useCallback, useEffect, useEffectEvent, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { KeyRound } from 'lucide-react'
import { api, apiURL } from './api'
import { nostrIdentity } from './account-identity'
import { formatAccountTime, shortDateTime } from './account-time'
import { ConfirmAction, Dialog } from './dialog'
import { DisplayError, errorMessage } from './errors'
import { useErrorReporter } from './error-provider'
import { ChevronRightIcon, DotsIcon, GlobeIcon, PlusIcon } from './openai-icons'
import { PanelStatus, usePanel } from './panels'
import { ChangePasswordDialog, SecurityTaskDialog } from './account-security-dialogs'
import { supportsPasskeys, type SecurityReturn, type SecurityTask } from './account-security-auth'
import { usePreferences } from './preferences'
import { SettingRow, SettingsGroup, StatusLabel } from './settings-components'
import { SidebarMenu } from './sidebar-menu'
import { passwordSettingsAction, type SettingsSection } from './settings-route'
import type { Account, RotateAPIKeyResponse } from './rpc/cloud/v1/accounts_pb'
import type { GetAccountSecurityResponse } from './rpc/cloud/v1/account_security_pb'
import './account-security.css'

type OpenSecurityTask = (task: SecurityTask, trigger: HTMLButtonElement) => void

type AccountActions = {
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

function useSecurityActions({account, updateAccount, securityReturn, consumeSecurityReturn}: AccountActions) {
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

function SecurityNotice({notice, error}: {notice: string; error: boolean}) {
  return notice && <p className={error ? 'error account-security-notice' : 'account-security-notice'}
    role={error ? 'alert' : 'status'}>{notice}</p>
}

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

function NostrSettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const {nostrEnabled, nostrPubkey, allowChanges} = methods
  if (!nostrEnabled && !nostrPubkey) return null
  return <SettingsGroup title="Nostr">
    <SettingRow label="公钥" description={nostrPubkey ? <span className="account-nostr-pubkey">{nostrIdentity(nostrPubkey)}</span> : undefined}>
      {allowChanges && (nostrPubkey
        ? <button type="button" className="chip danger" onClick={event => choose({kind: 'nostr-unlink'}, event.currentTarget)}>解除关联</button>
        : <button type="button" className="chip" onClick={event => choose({kind: 'nostr-link'}, event.currentTarget)}>关联</button>)}
    </SettingRow>
  </SettingsGroup>
}

function PasskeySettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const {timezone} = usePreferences()
  const [menu, setMenu] = useState<{id: string; name: string; anchor: HTMLButtonElement}>()
  const supported = methods.passkeysEnabled && supportsPasskeys(methods.passkeyOrigin)
  return <SettingsGroup className="account-passkeys" actions={supported && methods.allowChanges &&
    <button type="button" className="chip" onClick={event => choose({kind: 'passkey-add'}, event.currentTarget)}>
      <PlusIcon aria-hidden="true" />添加通行密钥
    </button>}>
    {!methods.passkeysEnabled && <p className="subtle account-list-status">此站点尚未启用通行密钥。</p>}
    {methods.passkeysEnabled && !supported && <p className="subtle account-list-status">当前浏览器或站点地址无法使用通行密钥。</p>}
    {supported && methods.passkeys.length === 0 && <p className="subtle account-list-status">尚未添加通行密钥。</p>}
    {methods.passkeys.map(item => <SettingRow key={item.id} label={<span className="account-session-label"><KeyRound aria-hidden="true" />{item.name}</span>}
      description={`创建于 ${formatAccountTime(item.createdAt, timezone, shortDateTime)}${item.lastUsedAt > 0n ? ` · 最近使用 ${formatAccountTime(item.lastUsedAt, timezone, shortDateTime)}` : ''}`}>
      {methods.allowChanges && <button type="button" className="icon" aria-label={`管理通行密钥 ${item.name}`}
        aria-haspopup="menu" aria-expanded={menu?.id === item.id} onClick={event => {
          setMenu(menu?.id === item.id ? undefined : {id: item.id, name: item.name, anchor: event.currentTarget})
        }}><DotsIcon aria-hidden="true" /></button>}
    </SettingRow>)}
    {menu && <SidebarMenu label={`管理通行密钥 ${menu.name}`} anchor={menu.anchor} align="end" close={() => setMenu(undefined)} items={[
      {id: 'rename', label: '重命名', action: () => { setMenu(undefined); choose({kind: 'passkey-rename', id: menu.id}, menu.anchor) }},
      {id: 'remove', label: '移除', danger: true, action: () => { setMenu(undefined); choose({kind: 'passkey-remove', id: menu.id}, menu.anchor) }},
    ]} />}
  </SettingsGroup>
}

function OIDCSettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const issuers = new Set(methods.oidcIdentities.map(item => item.issuer))
  const providers = methods.oidcProviders.filter(item => !issuers.has(item.issuer))
  if (!methods.oidcIdentities.length && !providers.length) return null
  return <SettingsGroup title="第三方登录">
    {methods.oidcIdentities.map(item => <SettingRow key={item.id} label={<><GlobeIcon aria-hidden="true" />{item.provider || item.issuer}</>}>
      <StatusLabel tone={item.available ? 'success' : 'warning'}>{item.available ? '已关联' : '提供方当前不可用'}</StatusLabel>
      {methods.allowChanges && <button type="button" className="chip danger" aria-label={`解除 ${item.provider || item.issuer} 关联`}
        onClick={event => choose({kind: 'oidc-remove', id: item.id}, event.currentTarget)}>解除关联</button>}
    </SettingRow>)}
    {providers.map(item => <SettingRow key={item.name} label={<><GlobeIcon aria-hidden="true" />{item.name}</>}>
      {methods.allowChanges ? <button type="button" className="chip" aria-label={`关联 ${item.name}`}
        onClick={event => choose({kind: 'oidc-link', provider: item.name}, event.currentTarget)}>关联</button>
        : <StatusLabel>可关联</StatusLabel>}
    </SettingRow>)}
  </SettingsGroup>
}

function APIValueRow({label, value, fallback, children}: {label: string; value?: string; fallback?: string; children?: ReactNode}) {
  const report = useErrorReporter()
  const input = useRef<HTMLInputElement>(null)
  const [copied, setCopied] = useState('')

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text)
      if (input.current?.value === text) setCopied(text)
    } catch {
      if (input.current?.value !== text) return
      setCopied('')
      input.current.focus()
      input.current.select()
      report(new DisplayError('复制失败，请手动复制。'))
    }
  }

  return <div className="setting-row account-api-key-row">
    {value ? <input type="text" className="account-api-key" aria-label={label} ref={input} value={value}
      readOnly autoComplete="off" spellCheck={false} onFocus={event => event.currentTarget.select()} /> :
      <span className="subtle">{fallback}</span>}
    <div className="settings-row-controls">
      {value && <button type="button" className="chip" aria-label={'复制 ' + label} onClick={() => void copy(value)}>
        <span aria-live="polite">{copied === value ? '已复制' : '复制'}</span>
      </button>}
      {children}
    </div>
  </div>
}

function ModelAPIKeySettings() {
  const report = useErrorReporter()
  const [key, setKey] = useState<Pick<RotateAPIKeyResponse, 'token' | 'lastFour'> | null>()
  const [confirmRotation, setConfirmRotation] = useState(false)
  const activeVisit = useRef<AbortSignal>(null)

  const loadKey = useCallback(async (signal: AbortSignal) => {
    setKey(undefined)
    try {
      const current = await api.getAPIKey({readOnly: true}, {signal})
      if (!signal.aborted) setKey(current)
    } catch (reason) {
      if (signal.aborted) return
      setKey(null)
      report(reason)
    }
  }, [report])

  useLayoutEffect(() => {
    const controller = new AbortController()
    activeVisit.current = controller.signal
    void loadKey(controller.signal)
    return () => controller.abort()
  }, [loadKey])

  async function rotateKey() {
    const signal = activeVisit.current
    if (!signal || signal.aborted) return
    try {
      const current = await api.rotateAPIKey({})
      if (signal.aborted) return
      setKey(current)
    } catch (reason) {
      if (!signal.aborted) throw reason
    }
  }

  return <>
    <SettingsGroup title="模型 API 密钥">
      <APIValueRow label="API 地址" value={apiURL('/v1').href} />
      {!key ? <div className="setting-row account-api-key-row">
        <span className="subtle" role="status">{key === undefined ? '正在读取密钥…' : '读取密钥失败'}</span>
        {key === null && <div className="settings-row-controls">
          <button type="button" className="chip" onClick={() => {
            if (activeVisit.current) void loadKey(activeVisit.current)
          }}>重试</button>
        </div>}
      </div> : <APIValueRow label="API 密钥" value={key.token} fallback={key.lastFour ? '••••' + key.lastFour : '暂无密钥'}>
        <button type="button" className="chip" onClick={event => {
          event.currentTarget.focus({preventScroll: true})
          setConfirmRotation(true)
        }}>轮换密钥</button>
      </APIValueRow>}
    </SettingsGroup>
    {confirmRotation && <ConfirmAction action={{
      title: '轮换 API 密钥',
      description: '生成新密钥后，旧密钥将立即失效。',
      label: '轮换密钥',
      danger: true,
      run: rotateKey,
    }} close={() => setConfirmRotation(false)} />}
  </>
}
