import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { api } from './api'
import { AuthenticatorCodeDialog, AuthenticatorSetupDialog, RecoveryCodesDialog } from './account-mfa'
import { formatAccountTime, shortDateTime } from './account-time'
import { Dialog } from './dialog'
import { DisplayError, errorMessage, errorReason } from './errors'
import { assertPasskey, openOIDC, passkeyError, registerPasskey, supportsPasskeys, type SecurityTask } from './account-security-auth'
import { NostrDialog, nostrSecurity, unlinkNostr } from './nostr-auth'
import { usePreferences } from './preferences'
import type { Account } from './rpc/cloud/v1/accounts_pb'
import type { BeginEmailChangeResponse, GetAccountSecurityResponse } from './rpc/cloud/v1/account_security_pb'

function useSecurityRequest(expired?: () => void) {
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

function SecurityForm({title, description, initialFocus, close, submit, primary, children, request}: {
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

function PasswordForm({adding, close, complete, request}: {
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

export function ChangePasswordDialog({close, complete}: {close: () => void; complete: () => void}) {
  const request = useSecurityRequest()
  return <PasswordForm close={close} complete={complete} request={request} />
}

function VerifyIdentity({accountID, security, task, close, complete}: {
  accountID: string; security: GetAccountSecurityResponse; task: SecurityTask; close: () => void; complete: () => void
}) {
  const request = useSecurityRequest()
  const password = useRef<HTMLInputElement>(null)
  const [nostr, setNostr] = useState(false)
  const canUsePasskey = security.passkeysEnabled && security.passkeys.length > 0 && supportsPasskeys(security.passkeyOrigin)
  const canUseNostr = security.nostrEnabled && !!security.nostrPubkey
  const linkedIssuers = new Set(security.oidcIdentities.filter(item => item.available).map(item => item.issuer))
  const providers = security.oidcProviders.filter(item => linkedIssuers.has(item.issuer))
  if (nostr) return <NostrDialog title="使用 Nostr 验证" primary="验证" close={() => setNostr(false)} action={async request => {
    await nostrSecurity('reauth', request)
    request.signal.throwIfAborted()
    complete()
  }} />
  return <Dialog title="验证身份" className="account-security-dialog"
    initialFocus={password} close={close} closeDisabled={request.busy}>
    <div className="account-verification-methods">
      {security.hasPassword && <form className="work-form" onSubmit={event => {
        event.preventDefault()
        const candidate = String(new FormData(event.currentTarget).get('password'))
        void request.run(async () => {
          await api.verifySecurityPassword({password: candidate})
          complete()
        })
      }}>
        <label>当前密码<input ref={password} name="password" type="password" autoComplete="current-password" disabled={request.busy} required /></label>
        <button className="primary" disabled={request.busy}>验证密码</button>
      </form>}
      {canUsePasskey && <button className="chip" disabled={request.busy} onClick={() => void request.run(async () => {
        await api.finishPasskeyReauth(await assertPasskey('reauth'))
        complete()
      })}>使用通行密钥验证</button>}
      {providers.map(({name}) => <button className="chip" key={name} disabled={request.busy} onClick={() => void request.run(async () => {
        const {authorizationUrl} = await api.beginOIDCReauth({provider: name})
        openOIDC(authorizationUrl, {accountID, task})
      })}>通过 {name} 验证</button>)}
      {canUseNostr && <button className="chip" disabled={request.busy} onClick={() => setNostr(true)}>使用 Nostr 验证</button>}
      {!security.hasPassword && !canUsePasskey && !canUseNostr && providers.length === 0 && <p className="subtle">当前浏览器没有可用于验证的登录方式。</p>}
      {request.busy && <p className="subtle" role="status">正在验证…</p>}
      {request.error && <p className="error" role="alert">{request.error}</p>}
    </div>
  </Dialog>
}

export function SecurityTaskDialog({account, security, task, close, complete, refreshVerification, sessionEnded}: {
  account: Account; security: GetAccountSecurityResponse; task: SecurityTask; close: () => void
  complete: (message: string, account?: Account) => void; refreshVerification: () => void; sessionEnded: (revoked?: boolean) => Promise<void>
}) {
  const {timezone} = usePreferences()
  const [verified, setVerified] = useState(security.recentlyVerified)
  const request = useSecurityRequest(() => setVerified(false))
  const passkey = task.kind === 'passkey-rename' || task.kind === 'passkey-remove'
    ? security.passkeys.find(item => item.id === task.id) : undefined
  const [name, setName] = useState(passkey?.name ?? '通行密钥')
  const field = useRef<HTMLInputElement>(null)
  const cancel = useRef<HTMLButtonElement>(null)
  const [address, setAddress] = useState('')
  const [verification, setVerification] = useState<BeginEmailChangeResponse>()
  const [recoveryCodes, setRecoveryCodes] = useState<string[]>()
  const [now, setNow] = useState(() => Date.now())
  const code = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (!verification || Number(verification.retryAt) <= now) return
    const timer = setTimeout(() => setNow(Date.now()), 1000)
    return () => clearTimeout(timer)
  }, [now, verification])
  useLayoutEffect(() => {
    if (verification && !request.busy) code.current?.focus({preventScroll: true})
  }, [verification, request.busy])

  if (!verified) return <VerifyIdentity accountID={account.id} security={security} task={task} close={close} complete={() => {
    setVerified(true)
    refreshVerification()
  }} />

  if (task.kind === 'password-add') return <PasswordForm adding close={close} request={request}
    complete={() => complete('密码已添加')} />

  if (recoveryCodes) return <RecoveryCodesDialog codes={recoveryCodes}
    close={() => complete(task.kind === 'authenticator-setup' ? '身份验证器 App 已启用' : '恢复码已更新')} />

  if (task.kind === 'authenticator-setup') return <AuthenticatorSetupDialog close={close} confirmed={setRecoveryCodes}
    reverify={() => setVerified(false)} />

  if (task.kind === 'authenticator-disable' || task.kind === 'authenticator-recovery-codes') {
    const disabling = task.kind === 'authenticator-disable'
    return <AuthenticatorCodeDialog title={disabling ? '关闭身份验证器 App' : '重新生成恢复码'} close={close}
      description={disabling ? '关闭后，原有恢复码和可信设备将失效。' : '新恢复码生成后，原有恢复码将失效。'}
      primary={disabling ? '关闭验证器' : '重新生成'} submit={async code => {
        try {
          if (disabling) {
            await api.disableAuthenticator({code})
            complete('身份验证器 App 已关闭')
          } else {
            const result = await api.regenerateAuthenticatorRecoveryCodes({code})
            setRecoveryCodes(result.recoveryCodes)
          }
        } catch (reason) {
          if (errorReason(reason) === 'security_verification_required') setVerified(false)
          else throw reason
        }
      }} />
  }

  if (task.kind === 'delete-account') {
    return <Dialog title="删除账号" description="账号和相关数据将被永久删除。" className="account-security-dialog confirmation-dialog"
      initialFocus={cancel} close={close} closeDisabled={request.busy}>
      {request.error && <p className="error dialog-confirmation-content" role="alert">{request.error}</p>}
      <div className="dialog-actions">
        <button ref={cancel} type="button" className="chip" onClick={close} disabled={request.busy}>取消</button>
        <button type="button" className="chip danger" disabled={request.busy} onClick={() => void request.run(async () => {
          await api.deleteOwnAccount({})
          await sessionEnded(true)
        })}>{request.busy ? '正在删除…' : '删除账号'}</button>
      </div>
    </Dialog>
  }

  if (task.kind === 'email') {
    const changing = !!account.email
    const wait = verification ? Math.max(0, Math.ceil((Number(verification.retryAt) - now) / 1000)) : 0
    async function sendCode() {
      const result = await api.beginEmailChange({email: address})
      if (code.current) code.current.value = ''
      setNow(Date.now())
      setVerification(result)
    }
    return <SecurityForm title={changing ? '更换邮箱' : '添加邮箱'} initialFocus={field} close={close} request={request}
      description={verification || !changing ? undefined : '验证新邮箱后，旧邮箱会收到通知，其他登录会话将退出。'}
      primary={verification ? (changing ? '确认更换' : '确认添加') : '发送验证码'} submit={async data => {
        if (!verification) return sendCode()
        const result = await api.confirmEmailChange({id: verification.id, code: String(data.get('code')).trim()})
        if (!result.account) throw new DisplayError('无法读取更新后的账号')
        complete(changing ? '邮箱已更新' : '邮箱已添加', result.account)
      }}>
      {verification ? <>
        <p className="account-security-description">验证码已发送至 <strong>{address}</strong>，有效期至 {formatAccountTime(verification.expiresAt, timezone, shortDateTime)}。</p>
        <label>验证码<input ref={code} name="code" inputMode="numeric" autoComplete="one-time-code" disabled={request.busy} required pattern="[0-9]{6}" maxLength={6} /></label>
        <button type="button" className="plain account-resend" disabled={request.busy || wait > 0} onClick={() => void request.run(sendCode)}>
          {wait ? `${wait} 秒后可重发` : '重新发送验证码'}
        </button>
      </> : <label>新邮箱<input ref={field} type="email" autoComplete="email" value={address} disabled={request.busy} required maxLength={254}
        onChange={event => setAddress(event.target.value)} /></label>}
    </SecurityForm>
  }

  if (task.kind === 'passkey-add' || task.kind === 'passkey-rename') {
    const adding = task.kind === 'passkey-add'
    return <SecurityForm title={adding ? '添加通行密钥' : '重命名通行密钥'} initialFocus={field} close={close}
      request={request} primary={adding ? '创建通行密钥' : '保存名称'} submit={async () => {
        if (task.kind === 'passkey-add') await registerPasskey(name.trim())
        else await api.renamePasskey({id: task.id, name: name.trim()})
        complete(adding ? '通行密钥已添加' : '通行密钥已重命名')
      }}>
      <label>名称<input ref={field} name="name" value={name} maxLength={80} required disabled={request.busy} onChange={event => setName(event.target.value)} /></label>
    </SecurityForm>
  }

  if (task.kind === 'oidc-link') {
    return <SecurityForm title={`关联 ${task.provider}`} close={close}
      request={request} primary="继续绑定" submit={async () => {
        const {authorizationUrl} = await api.beginOIDCLink({provider: task.provider})
        openOIDC(authorizationUrl)
      }} />
  }

  if (task.kind === 'nostr-link') {
    return <NostrDialog title="关联 Nostr" primary="关联" close={close} action={async request => {
      try {
        await nostrSecurity('link', request)
      } catch (reason) {
        if (errorReason(reason) !== 'security_verification_required') throw reason
        setVerified(false)
        return
      }
      const result = await api.getAccount({}, {signal: request.signal, timeoutMs: 15_000})
      complete('Nostr 已关联', result.account)
    }} />
  }

  if (task.kind === 'nostr-unlink') {
    return <Dialog title="解除 Nostr 关联" className="account-security-dialog confirmation-dialog" initialFocus={cancel}
      close={close} closeDisabled={request.busy}>
      <div className="dialog-confirmation-content">
        <p>此公钥将无法登录这个账号。</p>
        {request.error && <p className="error" role="alert">{request.error}</p>}
        <div className="dialog-actions">
          <button ref={cancel} type="button" className="chip" onClick={close} disabled={request.busy}>取消</button>
          <button type="button" className="chip danger" disabled={request.busy} onClick={() => void request.run(async () => {
            await unlinkNostr()
            try {
              const result = await api.getAccount({}, {timeoutMs: 15_000})
              complete('Nostr 已解除关联', result.account)
            } catch (reason) {
              if (ConnectError.from(reason).code !== Code.Unauthenticated) throw reason
              await sessionEnded()
            }
          })}>{request.busy ? '处理中…' : '解除关联'}</button>
        </div>
      </div>
    </Dialog>
  }

  const removingPasskey = task.kind === 'passkey-remove'
  const identity = security.oidcIdentities.find(item => item.id === task.id)
  const nameToRemove = removingPasskey ? passkey?.name : identity?.provider || identity?.issuer
  const title = removingPasskey ? '移除通行密钥' : '解除第三方登录关联'
  return <Dialog title={title} className="account-security-dialog confirmation-dialog" initialFocus={cancel} close={close} closeDisabled={request.busy}>
    <div className="dialog-confirmation-content">
      <p>{nameToRemove ? `「${nameToRemove}」` : '此登录方式'}将无法继续登录这个账号。</p>
      {request.error && <p className="error" role="alert">{request.error}</p>}
      <div className="dialog-actions">
        <button ref={cancel} type="button" className="chip" onClick={close} disabled={request.busy}>取消</button>
        <button type="button" className="chip danger" disabled={request.busy} onClick={() => void request.run(async () => {
          if (removingPasskey) await api.removePasskey({id: task.id})
          else await api.removeOIDCIdentity({id: task.id})
          complete(removingPasskey ? '通行密钥已移除' : '第三方登录关联已解除')
        })}>{request.busy ? '处理中…' : removingPasskey ? '移除通行密钥' : '解除关联'}</button>
      </div>
    </div>
  </Dialog>
}
