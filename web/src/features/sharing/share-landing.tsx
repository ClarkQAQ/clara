import { Code, ConnectError } from '@connectrpc/connect'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { appPages } from '../../app/routing/app-routes'
import { errorMessage } from '../../shared/errors/errors'
import { knowledgePath } from '../knowledge/knowledge-route'
import { LinkIcon, StackIcon } from '../../shared/ui/openai-icons'
import { sharedStoragePath } from './share-route'
import { sharingApi } from './sharing-api'
import { roleLabel, storageKindIcon } from './share-target'
import './share-landing.css'

type Preview = Awaited<ReturnType<typeof sharingApi.previewShareLink>>

const unavailable: Record<string, string> = {
  invalid: '邀请链接无效。',
  expired: '邀请链接已过期。',
  revoked: '邀请链接已撤销。',
  exhausted: '邀请链接的使用次数已用完。',
  member_removed: '你的访问权限已被移除，请联系资源所有者。',
}

const kindLabel: Record<string, string> = {
  file: '文件', folder: '文件夹', skill_pack: '技能包', sticker_pack: '贴纸包', space: '资料空间',
}

function shareDestination(preview: Preview) {
  if (preview.spaceId) return knowledgePath({spaceId: preview.spaceId})
  if (preview.entryId && preview.status !== 'owner') return sharedStoragePath(preview.entryId)
}

export function ShareLanding({token, identity, login, open, onUnauthenticated}: {
  token?: string
  identity?: string
  login: ReactNode
  open: (destination: string) => void
  onUnauthenticated: (message: string) => void
}) {
  const [preview, setPreview] = useState<Preview>()
  const [loadError, setLoadError] = useState('')
  const [retry, setRetry] = useState(0)
  const [acceptError, setAcceptError] = useState('')
  const [busy, setBusy] = useState(false)
  const accepting = useRef<AbortController>(null)

  function failed(reason: unknown, setError: (message: string) => void) {
    if (identity && ConnectError.from(reason).code === Code.Unauthenticated) onUnauthenticated(errorMessage(reason))
    else setError(errorMessage(reason))
  }

  useEffect(() => {
    if (!token) return
    const controller = new AbortController()
    setLoadError('')
    void sharingApi.previewShareLink({token}, {signal: controller.signal, timeoutMs: 15000}).then(result => {
      if (!controller.signal.aborted) setPreview(result)
    }).catch(reason => {
      if (!controller.signal.aborted) failed(reason, setLoadError)
    })
    return () => controller.abort()
  }, [token, retry])

  useEffect(() => () => accepting.current?.abort(), [])

  async function accept() {
    if (!token || !preview || accepting.current) return
    const controller = new AbortController()
    accepting.current = controller
    setBusy(true)
    setAcceptError('')
    try {
      const result = await sharingApi.acceptShareLink({token, confirmedRole: preview.role}, {
        signal: controller.signal, timeoutMs: 15000,
      })
      if (controller.signal.aborted) return
      const destination = shareDestination(result)
      if (result.status === 'already_joined' && destination) open(destination)
      else setPreview(result)
    } catch (reason) {
      if (!controller.signal.aborted) failed(reason, setAcceptError)
    } finally {
      if (!controller.signal.aborted) {
        accepting.current = null
        setBusy(false)
      }
    }
  }

  const pending = !!token && !preview && !loadError
  const status = token ? preview?.status : 'invalid'
  const canAccept = status === 'active' || status === 'role_changed'
  const hasAccess = status === 'already_joined' || status === 'owner'
  const confirmed = hasAccess && preview ? shareDestination(preview) : undefined
  const Icon = preview?.kind === 'space' ? StackIcon : preview?.name ? storageKindIcon(preview.kind) : LinkIcon
  const kind = preview ? kindLabel[preview.kind] : undefined
  const role = preview ? roleLabel[preview.role] : undefined
  const message = status ? unavailable[status] : undefined

  return <main className="login share-landing">
    <section className="login-card" aria-labelledby="share-invite-title" aria-busy={pending || busy}>
      <header className="share-landing-header">
        <span className="share-landing-icon"><Icon aria-hidden="true" /></span>
        <div>
          {kind && <p className="subtle">{kind}</p>}
          <h1 id="share-invite-title">{preview?.name || '分享邀请'}</h1>
        </div>
      </header>
      {preview?.name && (preview.ownerName || role) && <dl className="share-landing-details">
        {preview.ownerName && <div><dt>所有者</dt><dd>{preview.ownerName}</dd></div>}
        {role && <div><dt>权限</dt><dd>{role}</dd></div>}
      </dl>}
      {pending && <p role="status" className="subtle">正在读取邀请…</p>}
      {loadError && <>
        <p role="alert" className="error">{loadError}</p>
        <button type="button" className="chip" onClick={() => setRetry(value => value + 1)}>重试</button>
      </>}
      {message && <p role="status" className="subtle">{message}</p>}
      {status === 'role_changed' && <p role="alert" className="error">邀请权限已变更，请确认新的权限。</p>}
      {status === 'already_joined' && <p className="subtle">你已有访问权限。</p>}
      {status === 'owner' && <p className="subtle">你是此资源的所有者。</p>}
      {canAccept && (identity ? <>
        <p className="subtle share-landing-identity">当前账号 {identity}</p>
        {acceptError && <p role="alert" className="error">{acceptError}</p>}
        <button type="button" className="primary" disabled={busy} onClick={() => void accept()}>
          {busy ? '正在接受…' : '接受邀请'}
        </button>
      </> : <>
        <p className="subtle">登录后可接受邀请。</p>
        {login}
      </>)}
      {confirmed && <button type="button" className="primary" onClick={() => open(confirmed)}>打开资源</button>}
      <a className="chip" href={appPages.home}>返回 Clara</a>
    </section>
  </main>
}
