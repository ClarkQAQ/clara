import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ChevronRight } from 'lucide-react'
import { api, tokenKey } from './api'
import { ConfirmAction, Dialog } from './dialog'
import { PanelStatus, usePanel } from './panels'
import { ChangePasswordDialog, SecurityTaskDialog, securityTime } from './account-security-dialogs'
import { supportsPasskeys, type SecurityReturn, type SecurityTask } from './account-security-auth'
import type { Account, Session } from './rpc/clara/v1/accounts_pb'
import type { GetAccountSecurityResponse } from './rpc/clara/v1/account_security_pb'
import './account-security.css'

type Report = (error: unknown) => void
type Manager = 'passkeys' | 'oidc' | 'sessions'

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
  const security = usePanel(signal => api.getAccountSecurity({}, {signal}), account.id)
  const sessions = usePanel(signal => api.listSessions({}, {signal}), account.id)
  const [manager, setManager] = useState<Manager>()
  const [task, setTask] = useState<SecurityTask | undefined>(() => securityReturn?.pending?.accountID === account.id ? securityReturn.pending.task : undefined)
  const [password, setPassword] = useState(false)
  const [revoke, setRevoke] = useState<Session>()
  const [notice, setNotice] = useState(() => securityReturn ? returnMessages[securityReturn.status] : '')
  const [noticeError, setNoticeError] = useState(() => !!securityReturn && !['linked', 'verified'].includes(securityReturn.status))
  const methods = security.data

  useEffect(() => {
    if (securityReturn) consumeSecurityReturn()
  }, [consumeSecurityReturn, securityReturn])

  function complete(message: string, value?: Account) {
    if (value) {
      updateAccount(value)
      void sessions.refresh(true)
    }
    setNotice(message)
    setNoticeError(false)
    setTask(undefined)
    void security.refresh(true)
  }

  return <>
    <p className="account-security-intro">管理登录邮箱、通行密钥和登录会话。</p>
    {notice && <p className={noticeError ? 'error account-security-notice' : 'account-security-notice'} role={noticeError ? 'alert' : 'status'}>{notice}</p>}
    <h2>账号资料</h2>
    <div className="setting-group">
      <div className="setting-row">
        <span>登录邮箱<small>{account.email}</small></span>
        {methods?.emailChangeEnabled && <RowAction label="更换邮箱" disabled={!methods.allowChanges} onClick={() => setTask({kind: 'email'})}>更换</RowAction>}
        {methods && !methods.emailChangeEnabled && <small className="subtle">邮件服务未配置</small>}
      </div>
    </div>

    <h2>登录方式</h2>
    <PanelStatus busy={security.busy} error={security.error} refresh={() => void security.refresh()} />
    {methods && <>
      {!methods.allowChanges && <p className="subtle account-security-notice">代登录会话只能查看登录方式和邮箱设置。</p>}
      <div className="setting-group">
        <div className="setting-row">
          <span>通行密钥<small>使用设备解锁方式或硬件安全密钥登录。</small></span>
          <RowAction label="管理通行密钥" onClick={() => setManager('passkeys')}>
            {methods.passkeysEnabled || methods.passkeys.length ? `${methods.passkeys.length} 个` : '未启用'}
          </RowAction>
        </div>
        <div className="setting-row">
          <span>密码<small>{methods.hasPassword ? '使用登录邮箱和密码登录。' : '此账号尚未设置密码。'}</small></span>
          {methods.hasPassword && <RowAction label="更改密码" disabled={!methods.allowChanges} onClick={() => setPassword(true)}>更改</RowAction>}
        </div>
        <div className="setting-row">
          <span>第三方登录<small>管理可用于登录 Clara Cloud 的第三方账号。</small></span>
          <RowAction label="管理第三方登录" onClick={() => setManager('oidc')}>{methods.oidcIdentities.length} 个</RowAction>
        </div>
      </div>
    </>}

    <h2>登录会话</h2>
    <PanelStatus busy={sessions.busy} error={sessions.error} refresh={() => void sessions.refresh()} />
    {sessions.data && <div className="setting-group">
      <div className="setting-row">
        <span>活动会话<small>查看当前会话和其他仍有效的登录会话。</small></span>
        <RowAction label="管理活动会话" onClick={() => setManager('sessions')}>{sessions.data.sessions.length} 个</RowAction>
      </div>
    </div>}

    <ModelAPIKeySettings report={report} />

    {manager === 'passkeys' && methods && <PasskeyManager methods={methods} close={() => setManager(undefined)} choose={setTask} />}
    {manager === 'oidc' && methods && <OIDCManager methods={methods} close={() => setManager(undefined)} choose={setTask} />}
    {manager === 'sessions' && sessions.data && <Dialog className="account-security-dialog" title="活动会话" close={() => setManager(undefined)}>
      <div className="setting-group">
        {sessions.data.sessions.map(item => <div className="setting-row" key={item.id}>
          <span>{item.current ? '当前会话' : `登录会话 · ${item.id.slice(0, 8)}`}<small>有效至 {securityTime(item.expiresAt)}</small></span>
          <button type="button" className="chip danger" onClick={() => setRevoke(item)}>{item.current ? '退出' : '撤销'}</button>
        </div>)}
      </div>
    </Dialog>}
    {revoke && <ConfirmAction action={{
      title: revoke.current ? '退出当前会话' : '撤销登录会话',
      description: revoke.current ? '退出后需要重新登录。' : '使用此会话的设备需要重新登录。',
      label: revoke.current ? '退出登录' : '撤销会话',
      danger: true,
      run: async () => {
        if (revoke.current) return revokeCurrent()
        await api.revokeSession({id: revoke.id})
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
      close={() => setTask(undefined)} complete={complete} refreshVerification={() => void security.refresh(true)} />}
  </>
}

function RowAction({label, children, disabled, onClick}: {label: string; children: ReactNode; disabled?: boolean; onClick: () => void}) {
  return <button type="button" aria-label={label} className="plain account-row-action" disabled={disabled} onClick={onClick}>
    {children}<ChevronRight aria-hidden="true" />
  </button>
}

function PasskeyManager({methods, close, choose}: {methods: GetAccountSecurityResponse; close: () => void; choose: (task: SecurityTask) => void}) {
  const supported = methods.passkeysEnabled && supportsPasskeys(methods.passkeyOrigin)
  return <Dialog title="通行密钥" className="account-security-dialog" close={close}>
    {!methods.passkeysEnabled && <p className="subtle">此站点尚未启用通行密钥。</p>}
    {methods.passkeysEnabled && !supported && <p className="subtle">当前浏览器或站点地址无法使用通行密钥。</p>}
    {supported && methods.passkeys.length === 0 && <p className="subtle">尚未添加通行密钥。</p>}
    <div className="setting-group">
      {methods.passkeys.map(item => <div className="setting-row" key={item.id}>
        <span>{item.name}<small>创建于 {securityTime(item.createdAt)}{item.lastUsedAt > 0n ? ` · 最近使用 ${securityTime(item.lastUsedAt)}` : ''}</small></span>
        {methods.allowChanges && <div className="account-manager-actions">
          <button type="button" className="chip" aria-label={`重命名 ${item.name}`} onClick={() => choose({kind: 'passkey-rename', id: item.id})}>重命名</button>
          <button type="button" className="chip danger" aria-label={`移除 ${item.name}`} onClick={() => choose({kind: 'passkey-remove', id: item.id})}>移除</button>
        </div>}
      </div>)}
    </div>
    {supported && methods.allowChanges && <div className="dialog-actions account-manager-footer">
      <button type="button" className="primary" onClick={() => choose({kind: 'passkey-add'})}>添加通行密钥</button>
    </div>}
  </Dialog>
}

function OIDCManager({methods, close, choose}: {methods: GetAccountSecurityResponse; close: () => void; choose: (task: SecurityTask) => void}) {
  const issuers = new Set(methods.oidcIdentities.map(item => item.issuer))
  const providers = methods.oidcProviders.filter(item => !issuers.has(item.issuer))
  return <Dialog title="第三方登录" className="account-security-dialog" close={close}>
    {!methods.oidcIdentities.length && !providers.length && <p className="subtle">此站点尚未配置第三方登录。</p>}
    <div className="setting-group">
      {methods.oidcIdentities.map(item => <div className="setting-row" key={item.id}>
        <span>{item.provider || item.issuer}<small>{item.available ? '已关联' : '提供方当前不可用'}</small></span>
        {methods.allowChanges && <button type="button" className="chip danger" aria-label={`解除 ${item.provider || item.issuer} 关联`}
          onClick={() => choose({kind: 'oidc-remove', id: item.id})}>解除关联</button>}
      </div>)}
      {providers.map(item => <div className="setting-row" key={item.name}>
        <span>{item.name}<small>可关联</small></span>
        {methods.allowChanges && <button type="button" className="chip" aria-label={`关联 ${item.name}`} onClick={() => choose({kind: 'oidc-link', provider: item.name})}>关联</button>}
      </div>)}
    </div>
  </Dialog>
}

function ModelAPIKeySettings({report}: {report: Report}) {
  const [tail, setTail] = useState<string | null>()
  const [key, setKey] = useState('')
  const [confirmRotation, setConfirmRotation] = useState(false)
  const [rotating, setRotating] = useState(false)
  const rotationLock = useRef(false)

  async function loadKey(signal?: AbortSignal) {
    setTail(undefined)
    try {
      const current = await api.getAPIKey({}, {signal})
      setTail(current.lastFour)
    } catch (reason) {
      if (signal?.aborted) return
      setTail(null)
      report(reason)
    }
  }

  async function rotateKey() {
    if (rotationLock.current) return
    rotationLock.current = true
    setRotating(true)
    try {
      const value = await api.rotateAPIKey({})
      setKey(value.token)
      setTail(value.lastFour)
    } finally {
      rotationLock.current = false
      setRotating(false)
    }
  }

  useEffect(() => {
    const controller = new AbortController()
    void loadKey(controller.signal)
    return () => controller.abort()
  }, [])

  const keyStatus = tail === undefined ? '正在读取密钥状态…' : tail === null ? '密钥状态读取失败' : tail ? '•••• ' + tail : '尚未生成密钥'
  return <>
    <h2>模型 API 密钥</h2>
    <div className="setting-group">
      <div className="setting-row"><span>{keyStatus}<small>适用于 /v1 模型接口</small></span>
        <button type="button" className="chip" disabled={tail === undefined || rotating} onClick={event => {
          if (tail === null) {
            void loadKey()
          } else if (tail) {
            event.currentTarget.focus({preventScroll: true})
            setConfirmRotation(true)
          } else if (tail === '') {
            void rotateKey().catch(report)
          }
        }}>{tail === null ? '重新读取' : tail ? '轮换密钥' : '生成密钥'}</button>
      </div>
      {key && <label className="setting-row">复制新密钥<input value={key} readOnly onFocus={event => event.target.select()} /></label>}
    </div>
    {confirmRotation && <ConfirmAction action={{
      title: '轮换 API 密钥',
      description: '生成新密钥后，旧密钥将立即失效。',
      label: '轮换密钥',
      danger: true,
      run: rotateKey,
    }} close={() => setConfirmRotation(false)} />}
  </>
}

export function browserToken() {
  const hash = new URLSearchParams(location.hash.slice(1))
  const oidc = hash.get('auth')
  if (oidc && /^[0-9a-f]{64}$/.test(oidc)) {
    localStorage.setItem(tokenKey, oidc)
    history.replaceState(null, '', location.pathname)
  }
  return sessionStorage.getItem(tokenKey) ?? localStorage.getItem(tokenKey)
}
