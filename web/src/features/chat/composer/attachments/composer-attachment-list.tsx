import { ComposerAttachmentCard } from './composer-attachment-card'
import type { ComposerAttachment } from '../home-composer-draft'

export function ComposerAttachmentList({attachments, pendingUploads, draftLocked, uploading, retryUpload, removeAttachment, setAttachmentPreviewPath}: {
  attachments: ComposerAttachment[]
  pendingUploads: ComposerAttachment[]
  draftLocked: boolean
  uploading: boolean
  retryUpload: (file: ComposerAttachment) => void
  removeAttachment: (file: ComposerAttachment, button?: HTMLButtonElement) => void
  setAttachmentPreviewPath: (path: string) => void
}) {
  return <>
    <span className="composer-upload-announcement" role="status">{pendingUploads.length ? '正在上传附件…' : ''}</span>
    {(attachments.length > 0 || pendingUploads.length > 0) &&
      <div className="composer-attachments cloud-composer-attachments">
        <ul className="composer-file-cards" role="list" aria-label="附件">
          {[...attachments, ...pendingUploads].map((file, index) => file.failure ?
            <li key={file.path} className="composer-file-failure">
              <span role="alert"><strong>{file.name}</strong> {file.failure}</span>
              <button type="button" className="chip" disabled={draftLocked || uploading} onClick={() => retryUpload(file)}>{file.retryFile ? '重试' : '重新选择'}</button>
              <button type="button" className="chip" disabled={draftLocked} onClick={event => removeAttachment(file, event.currentTarget)}>移除</button>
            </li> : <ComposerAttachmentCard key={file.path} file={file}
            uploading={index >= attachments.length} disabled={draftLocked} onRemove={button => removeAttachment(file, button)}
            onPreview={button => {
              button.focus({preventScroll: true})
              setAttachmentPreviewPath(file.path)
            }} />)}
        </ul>
      </div>}
  </>
}
