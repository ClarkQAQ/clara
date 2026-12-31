import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { t } from '../../../../web/src/shared/i18n'
import { nameOf } from './asset-format'
import type { useSkillFile } from './use-skill-file'
import { lazy, Suspense } from 'react'
import { File as FileIcon } from 'lucide-react'
import { filePreviewKind, mediaPreviewHint } from '@clara/documents/web/file-preview-types'
import { ImageCanvas } from '@clara/documents/web/media/image-canvas'
import { FileMediaContent } from '@clara/documents/web/media/file-media'

const FileFormatContent = lazy(() => import('@clara/documents/web/formats/file-format-content'))

export function SkillFilePreview({binary, zoomActions, setIssue}: {
  binary: NonNullable<ReturnType<typeof useSkillFile>['binary']>
  zoomActions: HTMLSpanElement | null
  setIssue: (reason: unknown) => void
}) {
  const selection = binary.path
  const media = mediaPreviewHint(selection, binary.blob.type) || filePreviewKind(binary.blob.type)
  return (
    media === 'image' ? (
      <ImageCanvas key={binary.url} src={binary.url} name={selection} actions={zoomActions}
        onError={() => setIssue(new DisplayError(() => t('documents.imagePreviewError')))} />
    ) : media === 'audio' || media === 'video' ? (
      <FileMediaContent
        kind={media}
        name={selection}
        source={{ url: binary.url, size: binary.blob.size }}
        onError={() => setIssue(new DisplayError(() => t('documents.mediaError')))}
      />
    ) : binary.data && media ? (
      <Suspense fallback={<p role="status">{t('documents.opening')}</p>}>
        <FileFormatContent kind={media} name={selection} data={binary.data} editable={false} onDraft={() => {}} />
      </Suspense>
    ) : (
      <div className="node-empty">
        <FileIcon />
        <p>{t('documents.unavailable')}</p>
        <a href={binary.url} download={nameOf(selection)}>{t('documents.downloadFile')}</a>
      </div>
    )
  )
}
