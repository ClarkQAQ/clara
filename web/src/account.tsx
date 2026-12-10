import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { KeyRound, Smartphone, Tablet } from 'lucide-react'
import { api } from './api'
import { accountIdentity, accountInitials, nostrIdentity } from './account-identity'
import { formatAccountTime, shortDateTime } from './account-time'
import { ConfirmAction } from './dialog'
import { cloudPageURL, nativeDesktop } from './desktop-api'
import { DesktopIcon, GlobeIcon, PlusIcon } from './openai-icons'
import { PanelStatus, usePanel } from './panels'
import { ChangePasswordDialog, SecurityTaskDialog } from './account-security-dialogs'
import { supportsPasskeys, type SecurityReturn, type SecurityTask } from './account-security-auth'
import { usePreferences } from './preferences'
import { SettingRow, SettingsGroup, SettingsTabs, StatusLabel } from './settings-components'
import { SessionClientType, type Account, type Session } from './rpc/cloud/v1/accounts_pb'
import type { GetAccountSecurityResponse } from './rpc/cloud/v1/account_security_pb'
import './account-security.css'

type Report = (error: unknown) => void
type OpenSecurityTask = (task: SecurityTask, trigger: HTMLButtonElement) => void

const accountTabs = [
  {id: 'sign-in', label: '登录方式'},
  {id: 'sessions', label: '会话'},
  {id: 'api-key', label: 'API 密钥'},
]

const sessionPlatforms: Record<string, string> = {
  android: 'Android',
  chromeos: 'ChromeOS',
  ios: 'iOS',
  ipados: 'iPadOS',
  linux: 'Linux',
  macos: 'macOS',
  windows: 'Windows',
}

const returnMessages: Record<SecurityReturn['status'], string> = {
  linked: '第三方登录已关联',
  'link-error': '未能关联第三方登录，请重试',
  'link-conflict': '此第三方身份存在关联冲突，请检查已有的关联',
  verified: '身份验证成功',
  'verify-error': '第三方身份验证失败，请重试',
}

export function AccountSettings({account, updateAccount, revokeCurrent, securityReturn, consumeSecurityReturn, report}: {
  account: Account; updateAccount: (account: Account) => void; revokeCurrent: () => Promise<void>; report: Report
  securityReturn?: SecurityReturn; consumeSecurityReturn: () => void
}) {
  const {timezone} = usePreferences()
  const security = usePanel(signal => api.getAccountSecurity({}, {signal}), account.id)
  const sessions = usePanel(signal => api.listSessions({}, {signal}), account.id)
  const tabsId = useId()
  const [tab, setTab] = useState('sign-in')
  const [task, setTask] = useState<SecurityTask | undefined>(() => securityReturn?.pending?.accountID === account.id ? securityReturn.pending.task : undefined)
  const [password, setPassword] = useState(false)
  const [revoke, setRevoke] = useState<Session>()
  const [notice, setNotice] = useState(() => securityReturn ? returnMessages[securityReturn.status] : '')
  const [noticeError, setNoticeError] = useState(() => !!securityReturn && !['linked', 'verified'].includes(securityReturn.status))
  const trigger = useRef<HTMLButtonElement>(null)
  const restoreFocus = useRef(false)
  const methods = security.data
  const dialogOpen = password || Boolean(revoke || (task && methods?.allowChanges))
  const name = account.displayName.trim()

  useEffect(() => {
    if (securityReturn) consumeSecurityReturn()
  }, [consumeSecurityReturn, securityReturn])

  useLayoutEffect(() => {
    if (dialogOpen) {
      restoreFocus.current = true
    } else if (restoreFocus.current) {
      const button = trigger.current
      const destination = button?.isConnected && !button.disabled && !button.closest('[hidden]')
        ? button : document.getElementById(`${tabsId}-${tab}-tab`)
      destination?.focus({preventScroll: true})
      trigger.current = null
      restoreFocus.current = false
    }
  }, [dialogOpen, tabsId, tab])

  function openTask(next: SecurityTask, source: HTMLButtonElement) {
    trigger.current = source
    setTask(next)
  }

  function complete(message: string, value?: Account) {
    if (value) {
      updateAccount(value)
      void sessions.refresh(true)
    }
    setNotice(message)
    setNoticeError(false)
    if (task?.kind === 'passkey-remove' || task?.kind === 'oidc-remove' || task?.kind === 'nostr-unlink') trigger.current = null
    setTask(undefined)
    void security.refresh(true)
  }

  return <div className="account-settings">
    <div className="account-overview">
      <span className="avatar account-overview-avatar" aria-hidden="true">{accountInitials(account)}</span>
      <div className="account-overview-identity">
        {name && <strong>{name}</strong>}
        <span className={name ? 'subtle' : 'account-overview-email'}>{accountIdentity(account)}</span>
      </div>
      <div className="account-overview-actions">
        {methods?.emailChangeEnabled && <button type="button" className="chip" disabled={!methods.allowChanges}
          onClick={event => openTask({kind: 'email'}, event.currentTarget)}>{account.email ? '更换邮箱' : '添加邮箱'}</button>}
        {methods && !methods.emailChangeEnabled && <small className="subtle">邮件服务未配置</small>}
      </div>
    </div>
    {notice && <p className={noticeError ? 'error account-security-notice' : 'account-security-notice'} role={noticeError ? 'alert' : 'status'}>{notice}</p>}
    {methods && !methods.allowChanges && <p className="subtle account-security-notice">代登录会话只能查看登录方式和邮箱设置。</p>}

    <SettingsTabs id={tabsId} label="账号与安全" items={accountTabs} value={tab} onChange={setTab} />

    <div className="account-tab-panel" id={`${tabsId}-sign-in-panel`} role="tabpanel" tabIndex={0}
      aria-labelledby={`${tabsId}-sign-in-tab`} hidden={tab !== 'sign-in'}>
      <PanelStatus busy={security.busy} error={security.error} refresh={() => void security.refresh()} />
      {methods && <>
        <SettingsGroup>
          <SettingRow label="密码" description={!methods.hasPassword ? '尚未设置' : undefined}>
            {methods.hasPassword && <button type="button" className="chip" disabled={!methods.allowChanges} onClick={event => {
              trigger.current = event.currentTarget
              setPassword(true)
            }}>更改密码</button>}
          </SettingRow>
        </SettingsGroup>
        <PasskeySettings methods={methods} choose={openTask} />
        <OIDCSettings methods={methods} choose={openTask} />
        <NostrSettings methods={methods} choose={openTask} />
      </>}
    </div>
    <div className="account-tab-panel" id={`${tabsId}-sessions-panel`} role="tabpanel" tabIndex={0}
      aria-labelledby={`${tabsId}-sessions-tab`} hidden={tab !== 'sessions'}>
      <SettingsGroup title="活动会话">
        <PanelStatus busy={sessions.busy} error={sessions.error} refresh={() => void sessions.refresh()} />
        {sessions.data?.sessions.length === 0 && <p className="subtle account-list-status">暂无活动会话</p>}
        {sessions.data?.sessions.map(item => <SessionRow key={item.id} item={item} timezone={timezone}
          choose={source => {
            trigger.current = source
            setRevoke(item)
          }} />)}
      </SettingsGroup>
    </div>
    <div className="account-tab-panel" id={`${tabsId}-api-key-panel`} role="tabpanel" tabIndex={0}
      aria-labelledby={`${tabsId}-api-key-tab`} hidden={tab !== 'api-key'}>
      <ModelAPIKeySettings active={tab === 'api-key'} report={report} />
    </div>

    {revoke && <ConfirmAction action={{
      title: revoke.current ? '退出当前会话' : '撤销登录会话',
      description: revoke.current ? '退出后需要重新登录。' : '使用此会话的设备需要重新登录。',
      label: revoke.current ? '退出登录' : '撤销会话',
      danger: true,
      run: async () => {
        if (revoke.current) return revokeCurrent()
        await api.revokeSession({id: revoke.id})
        trigger.current = null
        await sessions.refresh(true)
      },
    }} close={() => setRevoke(undefined)} />}
    {password && <ChangePasswordDialog close={() => setPassword(false)} complete={() => {
      setPassword(false)
      setNotice('密码已更新')
      setNoticeError(false)
      void sessions.refresh(true)
    }} />}
    {task && methods?.allowChanges && <SecurityTaskDialog account={account} security={methods} task={task}
      close={() => setTask(undefined)} complete={complete} refreshVerification={() => void security.refresh(true)} sessionEnded={revokeCurrent} />}
  </div>
}

function SessionRow({item, timezone, choose}: {item: Session; timezone: string; choose: (trigger: HTMLButtonElement) => void}) {
  const platform = sessionPlatforms[item.platform]
  const Icon = item.platform === 'ipados' ? Tablet : item.platform === 'ios' || item.platform === 'android' ? Smartphone : DesktopIcon
  let title = '登录会话'
  switch (item.clientType) {
    case SessionClientType.BROWSER:
      title = item.browser || '浏览器'
      break
    case SessionClientType.DESKTOP:
      title = 'Clara Desktop'
      break
    case SessionClientType.DELEGATED:
      title = '代登录会话'
      break
  }
  const device = item.deviceName !== title ? item.deviceName : ''
  const details = [device, platform,
    item.signedInAt ? `登录于 ${formatAccountTime(item.signedInAt, timezone, shortDateTime)}` : '',
    `有效至 ${formatAccountTime(item.expiresAt, timezone, shortDateTime)}`,
  ].filter(Boolean).join(' · ')
  return <SettingRow className="account-session-row" label={<span className="account-session-label">
    <Icon aria-hidden="true" />
    <span>{title}</span>
    {item.current && <span className="account-session-current">当前会话</span>}
  </span>} description={details}>
    <button type="button" className="chip danger" onClick={event => choose(event.currentTarget)}>
      {item.current ? '退出登录' : '撤销会话'}
    </button>
  </SettingRow>
}

function NostrSettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const {nostrEnabled, nostrPubkey, allowChanges} = methods
  if (!nostrEnabled && !nostrPubkey) return null
  return <SettingsGroup title="Nostr">
    <SettingRow label="公钥" description={nostrPubkey ? <span className="account-nostr-pubkey">{nostrIdentity(nostrPubkey)}</span> : undefined}>
      {allowChanges && nativeDesktop && <a className="chip" href={cloudPageURL('/')} target="_blank" rel="noopener noreferrer">在浏览器管理</a>}
      {allowChanges && !nativeDesktop && (nostrPubkey
        ? <button type="button" className="chip danger" onClick={event => choose({kind: 'nostr-unlink'}, event.currentTarget)}>解除关联</button>
        : <button type="button" className="chip" onClick={event => choose({kind: 'nostr-link'}, event.currentTarget)}>关联</button>)}
    </SettingRow>
  </SettingsGroup>
}

function PasskeySettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const {timezone} = usePreferences()
  const supported = methods.passkeysEnabled && supportsPasskeys(methods.passkeyOrigin)
  return <SettingsGroup title="通行密钥" actions={supported && methods.allowChanges &&
    <button type="button" className="chip" onClick={event => choose({kind: 'passkey-add'}, event.currentTarget)}>
      <PlusIcon aria-hidden="true" />添加通行密钥
    </button>}>
    {!methods.passkeysEnabled && <p className="subtle account-list-status">此站点尚未启用通行密钥。</p>}
    {methods.passkeysEnabled && !supported && <p className="subtle account-list-status">当前浏览器或站点地址无法使用通行密钥。</p>}
    {supported && methods.passkeys.length === 0 && <p className="subtle account-list-status">尚未添加通行密钥。</p>}
    {methods.passkeys.map(item => <SettingRow key={item.id} label={<><KeyRound aria-hidden="true" />{item.name}</>}
      description={`创建于 ${formatAccountTime(item.createdAt, timezone, shortDateTime)}${item.lastUsedAt > 0n ? ` · 最近使用 ${formatAccountTime(item.lastUsedAt, timezone, shortDateTime)}` : ''}`}>
      {methods.allowChanges && <>
        <button type="button" className="chip" aria-label={`重命名 ${item.name}`}
          onClick={event => choose({kind: 'passkey-rename', id: item.id}, event.currentTarget)}>重命名</button>
        <button type="button" className="chip danger" aria-label={`移除 ${item.name}`}
          onClick={event => choose({kind: 'passkey-remove', id: item.id}, event.currentTarget)}>移除</button>
      </>}
    </SettingRow>)}
  </SettingsGroup>
}

function OIDCSettings({methods, choose}: {methods: GetAccountSecurityResponse; choose: OpenSecurityTask}) {
  const issuers = new Set(methods.oidcIdentities.map(item => item.issuer))
  const providers = methods.oidcProviders.filter(item => !issuers.has(item.issuer))
  return <SettingsGroup title="第三方登录">
    {!methods.oidcIdentities.length && !providers.length && <p className="subtle account-list-status">此站点尚未配置第三方登录。</p>}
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

function ModelAPIKeySettings({active, report}: {active: boolean; report: Report}) {
  const keyId = useId()
  const [tail, setTail] = useState<string | null>()
  const [key, setKey] = useState('')
  const [confirmRotation, setConfirmRotation] = useState(false)
  const [rotating, setRotating] = useState(false)
  const rotationLock = useRef(false)
  const activeVisit = useRef<AbortSignal>(null)

  async function loadKey(signal?: AbortSignal) {
    setTail(undefined)
    try {
      const current = await api.getAPIKey({}, {signal})
      if (!signal?.aborted) setTail(current.lastFour)
    } catch (reason) {
      if (signal?.aborted) return
      setTail(null)
      report(reason)
    }
  }

  async function rotateKey() {
    if (rotationLock.current) return
    const visit = activeVisit.current
    rotationLock.current = true
    setRotating(true)
    try {
      const value = await api.rotateAPIKey({})
      if (visit && !visit.aborted) setKey(value.token)
      setTail(value.lastFour)
    } finally {
      rotationLock.current = false
      setRotating(false)
    }
  }

  useLayoutEffect(() => {
    if (!active) {
      setKey('')
      return
    }
    const controller = new AbortController()
    activeVisit.current = controller.signal
    if (!rotationLock.current) void loadKey(controller.signal)
    return () => controller.abort()
  }, [active])

  const keyStatus = tail === undefined ? '正在读取密钥状态…' : tail === null ? '密钥状态读取失败' : tail ? '•••• ' + tail : '尚未生成密钥'
  return <>
    <SettingsGroup title="/v1 模型 API 密钥">
      <SettingRow label={<span role="status">{keyStatus}</span>}>
        <button type="button" className="chip" disabled={tail === undefined || rotating} onClick={event => {
          if (tail === null) {
            void loadKey(activeVisit.current ?? undefined)
          } else if (tail) {
            event.currentTarget.focus({preventScroll: true})
            setConfirmRotation(true)
          } else if (tail === '') {
            void rotateKey().catch(report)
          }
        }}>{rotating ? '正在生成…' : tail === null ? '重新读取' : tail ? '轮换密钥' : '生成密钥'}</button>
      </SettingRow>
      {active && key && <SettingRow label="复制新密钥" controlId={keyId} stacked>
        <input className="account-api-key" id={keyId} value={key} readOnly onFocus={event => event.target.select()} />
      </SettingRow>}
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
