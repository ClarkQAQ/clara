import { t } from '../../../../web/src/shared/i18n'
import { useState, type RefObject } from 'react'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import type { WikiEditorMode, WikiEditorSession, WikiSyncStatus } from './wiki-collaboration'

export function MarkdownRecovery({status, editable, switching, chooseMode, session}: {
  status?: WikiSyncStatus
  editable: boolean
  switching: boolean
  chooseMode: (next: WikiEditorMode) => Promise<boolean>
  session: RefObject<WikiEditorSession | null>
}) {
  const report = useErrorReporter()
  const [recovery, setRecovery] = useState(false)
  const draft = status?.draft
  const source = status?.source
  const conflict = status?.conflict ?? source?.conflict
  return <>
    {draft !== undefined && <div className="wiki-state wiki-editor-notice">
      <p role="status">{t('documents.recovery.updated')}</p>
      <button type="button" className="chip" onClick={() => setRecovery(true)}>{t('documents.recovery.view')}</button>
    </div>}
    {status?.error && status.dirty && editable && !conflict && <div className="wiki-editor-notice">
      <button type="button" className="chip" onClick={() => session.current?.retry?.()}>{t('documents.recovery.retry')}</button>
    </div>}
    {conflict && <div className="wiki-editor-notice">
      <p role="alert">{t('documents.recovery.conflict')}</p>
      <details><summary>{t('documents.recovery.server')}</summary><pre>{conflict.markdown}</pre></details>
      <div className="wiki-editor-notice-actions">
        <button type="button" className="chip" disabled={!editable} onClick={() => session.current?.resolveConflict?.(true)}>{t('documents.recovery.accept')}</button>
        <button type="button" className="chip" disabled={!editable} onClick={() => session.current?.resolveConflict?.(false)}>{t('documents.recovery.keep')}</button>
      </div>
    </div>}
    {recovery && draft !== undefined && <Dialog title={t('documents.recovery.local')} close={() => setRecovery(false)} className="wiki-source-dialog">
      <label className="work-form">{t('documents.recovery.markdown')}<textarea rows={12} value={draft} readOnly /></label>
      <div className="dialog-actions">
        <button type="button" className="chip" onClick={() => {
          session.current?.clearDraft?.()
          setRecovery(false)
        }}>{t('documents.recovery.discard')}</button>
        <button type="button" className="chip" onClick={() => void navigator.clipboard.writeText(draft).catch(report)}>{t('documents.copyMarkdown')}</button>
        {editable && <button type="button" className="primary" disabled={switching} onClick={() => void chooseMode('source').then(changed => {
          if (!changed) return
          session.current?.changeSource?.(draft)
          session.current?.clearDraft?.()
          setRecovery(false)
        })}>{t('documents.recovery.apply')}</button>}
      </div>
    </Dialog>}
  </>
}
