import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { t } from '../../../web/src/shared/i18n'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { Switch } from '../../../web/src/shared/ui/form-controls'
import { field } from '../../../web/src/shared/ui/forms/form-data'
import { upload } from './api'

export function Upload({admin, kind, id = '', directory = '', close, refresh}: {
  admin: boolean; kind: 'loadImage' | 'loadArtifact' | 'upload'; id?: string; directory?: string
  close: () => void; refresh: () => void
}) {
  const report = useErrorReporter()
  const request = useRef<AbortController>(null)
  const [busy, setBusy] = useState(false)
  const [progress, setProgress] = useState<number | 'processing'>()
  const title = t(kind === 'loadImage' ? 'container.importImage' : kind === 'loadArtifact' ? 'container.importArchive' : 'container.upload')
  useEffect(() => () => request.current?.abort(), [])
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (request.current) return
    const form = new FormData(event.currentTarget)
    const file = form.get('file')
    if (!(file instanceof File)) return
    const params: Record<string, string> = kind === 'upload' ? {path: directory + file.name, overwrite: String(form.has('overwrite'))} :
      {name: field(form, 'name') || file.name, platform: field(form, 'platform')}
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    try {
      await upload(admin, kind, id, params, file, setProgress, controller.signal)
      refresh()
      close()
    } catch (error) {
      if (!controller.signal.aborted) report(error)
    } finally {
      request.current = null
      setBusy(false)
    }
  }
  return <Dialog title={title} close={close}>
    <form className="work-form panel-edit" onSubmit={submit}>
      <fieldset disabled={busy}>
        <label>{t('container.file')}<input name="file" type="file" required /></label>
        {kind === 'upload' && <Switch label={t('container.overwrite')} name="overwrite" />}
        {kind !== 'upload' && <label>{t('common.name')}<input name="name" placeholder={t('admin.optional')} /></label>}
        {kind === 'loadImage' && <label>{t('container.platform')}<input name="platform" placeholder="linux/amd64" /></label>}
      </fieldset>
      {busy && (progress === 'processing' ? <p role="status">{t('common.processing')}</p> :
        <progress max={100} value={progress} aria-label={title} />)}
      <div className="panel-actions">
        <button className="chip" type="button" onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={busy}>{title}</button>
      </div>
    </form>
  </Dialog>
}
