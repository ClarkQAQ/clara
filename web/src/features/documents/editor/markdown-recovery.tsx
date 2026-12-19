import { useState, type RefObject } from 'react'
import { Dialog } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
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
      <p role="status">服务器恢复了页面版本，先前的本地编辑已保留。</p>
      <button type="button" className="chip" onClick={() => setRecovery(true)}>查看本地草稿</button>
    </div>}
    {status?.error && status.dirty && editable && !conflict && <div className="wiki-editor-notice">
      <button type="button" className="chip" onClick={() => session.current?.retry?.()}>重试保存</button>
    </div>}
    {conflict && <div className="wiki-editor-notice">
      <p role="alert">服务器上有更新。你可以采用最新原文，或核对后保存下方的草稿。</p>
      <details><summary>查看服务器原文</summary><pre>{conflict.markdown}</pre></details>
      <div className="wiki-editor-notice-actions">
        <button type="button" className="chip" disabled={!editable} onClick={() => session.current?.resolveConflict?.(true)}>采用服务器原文</button>
        <button type="button" className="chip" disabled={!editable} onClick={() => session.current?.resolveConflict?.(false)}>保存当前草稿</button>
      </div>
    </div>}
    {recovery && draft !== undefined && <Dialog title="本地正文草稿" close={() => setRecovery(false)} className="wiki-source-dialog">
      <label className="work-form">Markdown 草稿<textarea rows={12} value={draft} readOnly /></label>
      <div className="dialog-actions">
        <button type="button" className="chip" onClick={() => {
          session.current?.clearDraft?.()
          setRecovery(false)
        }}>舍弃草稿</button>
        <button type="button" className="chip" onClick={() => void navigator.clipboard.writeText(draft).catch(report)}>复制 Markdown</button>
        {editable && <button type="button" className="primary" disabled={switching} onClick={() => void chooseMode('source').then(changed => {
          if (!changed) return
          session.current?.changeSource?.(draft)
          session.current?.clearDraft?.()
          setRecovery(false)
        })}>应用草稿</button>}
      </div>
    </Dialog>}
  </>
}
