import { ComposerAttachmentCard } from './composer-attachment-card'
import type { ComposerAttachment } from '../home-composer-draft'

export function ComposerAttachmentList({attachments, pendingUploads, draftLocked, removeAttachment, setAttachmentPreviewPath}: {
  attachments: ComposerAttachment[]
  pendingUploads: ComposerAttachment[]
  draftLocked: boolean
  removeAttachment: (file: ComposerAttachment, button?: HTMLButtonElement) => void
  setAttachmentPreviewPath: (path: string) => void
}) {
  return <>
    <span className="composer-upload-announcement" role="status">{pendingUploads.length ? '正在上传附件…' : ''}</span>
    {(attachments.length > 0 || pendingUploads.length > 0) &&
      <div className="composer-attachments cloud-composer-attachments">
        <ul className="composer-file-cards" role="list" aria-label="附件">
          {[...attachments, ...pendingUploads].map((file, index) => <ComposerAttachmentCard key={file.path} file={file}
            uploading={index >= attachments.length} disabled={draftLocked} onRemove={button => removeAttachment(file, button)}
            onPreview={button => {
              button.focus({preventScroll: true})
              setAttachmentPreviewPath(file.path)
            }} />)}
        </ul>
      </div>}
  </>
}
