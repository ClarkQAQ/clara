import { webTimeouts } from '../../../web/src/shared/api/timeouts'
import { loadWebTimeouts } from '../../../web/src/shared/api/api'
import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { t } from '../../../web/src/shared/i18n'
import { Code, ConnectError } from '@connectrpc/connect'
import { useEffect, useRef, useState, type ComponentType, type ReactNode } from 'react'
import { appPages } from '../../../web/src/app/routing/app-routes'
import { destinations, presentation } from './modules.gen'
import { LinkIcon, StackIcon } from '../../../web/src/shared/ui/openai-icons'
import { sharingApi } from './sharing-api'
import { roleLabel, storageKindIcon } from './share-target'
import './share-landing.css'

type Preview = Awaited<ReturnType<typeof sharingApi.previewShareLink>>

const unavailable: Record<string, string> = {
  get invalid() { return t('sharing.invalid') },
  get expired() { return t('sharing.expiredInvite') },
  get revoked() { return t('sharing.revokedInvite') },
  get exhausted() { return t('sharing.fullInvite') },
  get member_removed() { return t('sharing.denied') },
}

const kindLabel: Record<string, string> = {
  get file() { return t('documents.file') }, get folder() { return t('documents.folder') }, get skill() { return t('knowledge.skill') }, get memory() { return t('knowledge.memory') }, get page() { return t('knowledge.page') },
}

const labels: Record<string, {label: () => string; icon: ComponentType}> = presentation
const openTarget: Record<string, (preview: Preview) => string | undefined> = destinations

function shareDestination(preview: Preview) {
  return (openTarget[preview.kind] ?? (preview.entryId ? openTarget.storage : undefined))?.(preview)
}

export function ShareLanding({token, identity, login, open, onUnauthenticated}: {
  token?: string
  identity?: string
  login: ReactNode
  open: (destination: string) => void
  onUnauthenticated: (reason: unknown) => void
}) {
  const [preview, setPreview] = useState<Preview>()
  const [loadError, setLoadError] = useErrorMessage()
  const [retry, setRetry] = useState(0)
  const [acceptError, setAcceptError] = useErrorMessage()
  const [busy, setBusy] = useState(false)
  const accepting = useRef<AbortController>(null)

  function failed(reason: unknown, setError: (reason: unknown) => void) {
    if (identity && ConnectError.from(reason).code === Code.Unauthenticated) onUnauthenticated(reason)
    else setError(reason)
  }

  useEffect(() => {
    if (!token) return
    const controller = new AbortController()
    setLoadError(undefined)
    void loadWebTimeouts().then(() => sharingApi.previewShareLink({token}, {signal: controller.signal, timeoutMs: webTimeouts.http_timeout})).then(result => {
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
    setAcceptError(undefined)
    try {
      const result = await sharingApi.acceptShareLink({token, confirmedRole: preview.role}, {
        signal: controller.signal, timeoutMs: webTimeouts.http_timeout,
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
  const display = preview && labels[preview.kind]
  const Icon = display?.icon ?? (preview?.kind === 'page' ? StackIcon : preview?.name ? storageKindIcon(preview.kind) : LinkIcon)
  const kind = display?.label() ?? (preview ? kindLabel[preview.kind] : undefined)
  const role = preview ? roleLabel[preview.role] : undefined
  const message = status ? unavailable[status] : undefined

  return <main className="login share-landing">
    <section className="login-card" aria-labelledby="share-invite-title" aria-busy={pending || busy}>
      <header className="share-landing-header">
        <span className="share-landing-icon"><Icon aria-hidden="true" /></span>
        <div>
          {kind && <p className="subtle">{kind}</p>}
          <h1 id="share-invite-title">{preview?.name || t('sharing.invitation')}</h1>
        </div>
      </header>
      {preview?.name && (preview.ownerName || role) && <dl className="share-landing-details">
        {preview.ownerName && <div><dt>{t('library.owner')}</dt><dd>{preview.ownerName}</dd></div>}
        {role && <div><dt>{t('sharing.access')}</dt><dd>{role}</dd></div>}
      </dl>}
      {pending && <p role="status" className="subtle">{t('sharing.loading')}</p>}
      {loadError && <>
        <p role="alert" className="error">{loadError}</p>
        <button type="button" className="chip" onClick={() => setRetry(value => value + 1)}>{t('common.retry')}</button>
      </>}
      {message && <p role="status" className="subtle">{message}</p>}
      {status === 'role_changed' && <p role="alert" className="error">{t('sharing.changed')}</p>}
      {status === 'already_joined' && <p className="subtle">{t('sharing.hasAccess')}</p>}
      {status === 'owner' && <p className="subtle">{t('sharing.owner')}</p>}
      {canAccept && (identity ? <>
        <p className="subtle share-landing-identity">{t('sharing.current', { identity })}</p>
        {acceptError && <p role="alert" className="error">{acceptError}</p>}
        <button type="button" className="primary" disabled={busy} onClick={() => void accept()}>
          {busy ? t('sharing.accepting') : t('sharing.accept')}
        </button>
      </> : <>
        <p className="subtle">{t('sharing.signIn')}</p>
        {login}
      </>)}
      {confirmed && <button type="button" className="primary" onClick={() => open(confirmed)}>{t('sharing.open')}</button>}
      <a className="chip" href={appPages.home}>{t('auth.back')}</a>
    </section>
  </main>
}
