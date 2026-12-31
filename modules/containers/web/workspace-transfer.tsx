import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import { t } from '../../../web/src/shared/i18n'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { RoundedTextarea, Switch } from '../../../web/src/shared/ui/form-controls'
import { action } from './api'

function workspace(value: string) {
  if (!/^(?:local|container|device|ssh|sftp):\/\//.test(value) || !URL.canParse(value)) {
    throw new DisplayError(() => t('container.invalidURL'))
  }
  const url = new URL(value)
  if (url.search || url.hash || (url.protocol === 'local:' ? url.host : !url.host)) {
    throw new DisplayError(() => t('container.invalidURL'))
  }
  return url
}

export function WorkspaceTransfer({admin, id, kind, prefix, name, locked, refresh, close}: {
  admin: boolean; id: string; kind: 'copy' | 'move'; prefix: string; name?: string; locked: boolean
  refresh: () => void; close: () => void
}) {
  const directory = 'container://' + id + prefix.split('/').map(encodeURIComponent).join('/')
  const [from, setFrom] = useState(name ? directory + encodeURIComponent(name) : '')
  const [target, setTarget] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useErrorMessage()
  const request = useRef<AbortController>(null)
  const label = t(kind === 'copy' ? 'common.copy' : 'container.move')
  const basename = from.trim().replace(/\/+$/, '').split('/').at(-1)
  const to = target ?? (name || !basename ? '' : directory + basename)
  const current = (url: URL) => url.protocol === 'container:' && url.host === id
  useEffect(() => () => request.current?.abort(), [])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (request.current) return
    const overwrite = new FormData(event.currentTarget).has('overwrite')
    const controller = new AbortController()
    request.current = controller
    setError(undefined)
    setBusy(true)
    try {
      const source = workspace(from.trim())
      const destination = workspace(to.trim())
      if (!current(source) && !current(destination)) throw new DisplayError(() => t('container.workspaceRequired'))
      if (source.href === destination.href) throw new DisplayError(() => t('container.sameTarget'))
      if (locked && (kind === 'move' || current(destination))) throw new DisplayError(() => t('error.reason.container_read_only'))
      await action(admin, kind, id, {from: from.trim(), to: to.trim(), overwrite}, controller.signal)
      refresh()
      close()
    } catch (reason) {
      if (!controller.signal.aborted) setError(reason)
    } finally {
      request.current = null
      setBusy(false)
    }
  }
  return <Dialog title={label} close={close} className="container-editor">
    <form className="work-form panel-edit" onSubmit={submit}>
      <fieldset disabled={busy}>
        <label>{t('container.from')}<RoundedTextarea rows={2} required value={from} readOnly={locked} placeholder="container://…/…"
          autoCapitalize="off" spellCheck={false} onChange={event => setFrom(event.target.value.replace(/[\r\n]/g, ''))} /></label>
        <label>{t('container.to')}<RoundedTextarea rows={2} required value={to} placeholder="local:///…"
          autoCapitalize="off" spellCheck={false} onChange={event => setTarget(event.target.value.replace(/[\r\n]/g, ''))} /></label>
        <Switch label={t('container.replaceTarget')} name="overwrite" />
        {kind === 'move' && <small>{t('container.moveWarning')}</small>}
      </fieldset>
      {error && <p className="error" role="alert">{error}</p>}
      <div className="panel-actions">
        <button className="chip" type="button" onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={busy}>{busy ? t('common.processing') : label}</button>
      </div>
    </form>
  </Dialog>
}
