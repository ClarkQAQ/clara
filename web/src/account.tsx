import { useEffect, useRef, useState } from 'react'
import { api, tokenKey } from './api'
import { ConfirmAction } from './dialog'
import type { Session } from './rpc/clara/v1/accounts_pb'

type Report = (error:unknown) => void

export function AccountSettings({report}: {report:Report}) {
  const [sessions, setSessions] = useState<Session[]>([])
  const [tail, setTail] = useState<string | null>()
  const [key, setKey] = useState('')
  const [confirmRotation, setConfirmRotation] = useState(false)
  const [rotating, setRotating] = useState(false)
  const rotationLock = useRef(false)
  const [changed, setChanged] = useState(false)
  const [usage, setUsage] = useState<{tokens:bigint;tokenQuota:bigint;storageBytes:bigint;storageQuota:bigint}>()
  async function refresh() {
    const [result, usage] = await Promise.all([api.listSessions({}), api.getUsage({})])
    setSessions(result.sessions)
    setUsage(usage)
  }
  async function loadKey() {
    setTail(undefined)
    try {
      const current = await api.getAPIKey({})
      setTail(current.lastFour)
    } catch (reason) {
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
    void refresh().catch(report)
    void loadKey()
  }, [])
  const keyStatus = tail === undefined ? '正在读取密钥状态…' : tail === null ? '密钥状态读取失败'
    : tail ? '•••• ' + tail : '尚未生成密钥'
  return <>
    {usage && <><h2>使用情况</h2><div className="setting-group">
      <div className="setting-row"><span>本月 Agent 模型用量</span><small>{String(usage.tokens)}{usage.tokenQuota ? ' / ' + String(usage.tokenQuota) : ''} tokens</small></div>
      <div className="setting-row"><span>账号文件存储</span><small>{String(usage.storageBytes)}{usage.storageQuota ? ' / ' + String(usage.storageQuota) : ''} B</small></div>
    </div></>}
    <h2>账号安全</h2>
    <div className="setting-group">
      <form className="device-form" onSubmit={event => {
        event.preventDefault()
        const form = event.currentTarget
        const data = new FormData(form)
        void api.changePassword({oldPassword:String(data.get('old')),newPassword:String(data.get('new'))}).then(() => {
          form.reset()
          setChanged(true)
          return refresh()
        }).catch(report)
      }}>
        <div className="field-grid">
          <label>当前密码<input type="password" name="old" autoComplete="current-password" required /></label>
          <label>新密码<input type="password" name="new" autoComplete="new-password" minLength={10} required /></label>
        </div>
        <button className="chip">更改密码</button>
        {changed && <span className="subtle"> 密码已更新</span>}
      </form>
      {sessions.map(item => <div className="setting-row" key={item.id}>
        <span>登录会话 · {item.id.slice(0, 8)}<small>有效至 {new Date(Number(item.expiresAt)).toLocaleString()}</small></span>
        <button className="plain danger" onClick={() => void api.revokeSession({id:item.id}).then(refresh).catch(report)}>撤销</button>
      </div>)}
    </div>
    <h2>模型 API 密钥</h2>
    <div className="setting-group">
      <div className="setting-row"><span>{keyStatus}<small>适用于 /v1 模型接口</small></span>
        <button className="chip" disabled={tail === undefined || rotating} onClick={event => {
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
    localStorage.setItem(tokenKey,oidc)
    history.replaceState(null,'',location.pathname)
  }
  return sessionStorage.getItem(tokenKey) ?? localStorage.getItem(tokenKey)
}
