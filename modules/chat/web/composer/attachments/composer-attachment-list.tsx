import { t } from '../../../../../web/src/shared/i18n'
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
    <span className="composer-upload-announcement" role="status">{pendingUploads.length ? t('chat.composer.uploadingFiles') : ''}</span>
    {(attachments.length > 0 || pendingUploads.length > 0) &&
      <div className="composer-attachments cloud-composer-attachments">
        <ul className="composer-file-cards" role="list" aria-label={t('chat.composer.attachments')}>
          {[...attachments, ...pendingUploads].map((file, index) => file.failure ?
            <li key={file.path} className="composer-file-failure">
              <span role="alert"><strong>{file.name}</strong> {file.failure}</span>
              <button type="button" className="chip" disabled={draftLocked || uploading} onClick={() => retryUpload(file)}>{file.retryFile ? t('common.retry') : t('chat.composer.reselect')}</button>
              <button type="button" className="chip" disabled={draftLocked} onClick={event => removeAttachment(file, event.currentTarget)}>{t('chat.composer.removeItem')}</button>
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
