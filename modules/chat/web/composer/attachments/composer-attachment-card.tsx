import { t } from '../../../../../web/src/shared/i18n'
import { useEffect, useId, useState, type Ref } from 'react'
import { AudioLines, CirclePlay, File, FileAudio, FileCode, FileImage, FileSpreadsheet, FileText, FileVideo, Folder, Globe, Presentation, X, type LucideIcon } from 'lucide-react'
import { PreviewImage } from '../../../../../web/src/shared/ui/preview-image'
import { prepareFilePreview, type ImagePreview } from '../../../../../web/src/shared/api/transfers'
import { composerAttachmentKind, type ComposerAttachmentKind } from './composer-attachments'
import { filePreviewKind } from '@clara/documents/web/file-preview-types'
import type { ComposerAttachment } from '../home-composer-draft'

const fileIcons: Record<ComposerAttachmentKind, LucideIcon> = {
  image: FileImage, audio: FileAudio, video: FileVideo, web: Globe, code: FileCode,
  csv: FileSpreadsheet, tsv: FileSpreadsheet, xlsx: FileSpreadsheet, pptx: Presentation,
  docx: FileText, markdown: FileText, pdf: FileText, text: FileText,
}

type CardActions = {
  uploading?: boolean
  disabled?: boolean
  onPreview?: (button: HTMLButtonElement) => void
  onRemove?: (button: HTMLButtonElement) => void
}

type Thumbnail = ImagePreview & {url: string}

export function ComposerAttachmentCard({file, uploading, ...actions}: CardActions & {file: ComposerAttachment}) {
  const kind = file.directory ? undefined : composerAttachmentKind(file.name, file.mime)
  const [thumbnail, setThumbnail] = useState<Thumbnail>()
  const {image, path} = file

  useEffect(() => {
    if (uploading || kind !== 'image') return
    if (image) {
      const url = URL.createObjectURL(image)
      setThumbnail({url})
      return () => URL.revokeObjectURL(url)
    }
    const request = new AbortController()
    void prepareFilePreview(path, request.signal).then(grant => {
      if (!request.signal.aborted && filePreviewKind(grant.contentType) === 'image') setThumbnail(grant)
    }).catch(() => {})
    return () => request.abort()
  }, [image, kind, path, uploading])

  return <AttachmentCard {...actions} name={file.name} directory={file.directory} kind={kind} uploading={uploading} thumbnail={thumbnail} />
}

export function AttachmentCard({ref, name, directory, kind, thumbnail, uploading, disabled, onPreview, onRemove}: CardActions & {
  ref?: Ref<HTMLLIElement>; name: string; directory?: boolean; kind?: ComposerAttachmentKind; thumbnail?: Thumbnail
}) {
  const Icon = kind ? fileIcons[kind] : (directory ? Folder : File)
  const MediaIcon = kind === 'video' ? CirclePlay : kind === 'audio' ? AudioLines : undefined
  const uploadingLabel = useId()
  return <li ref={ref} className="composer-file-card" data-uploading={uploading || undefined}>
    <div className="composer-file-visual">
      {uploading ? <span id={uploadingLabel} className="composer-file-uploading">{t('chat.composer.uploading')}</span>
        : thumbnail ? <PreviewImage src={thumbnail.url} preview={thumbnail} fallback={<File aria-hidden="true" />} />
        : MediaIcon ? <MediaIcon className="composer-file-media-icon" aria-hidden="true" />
        : <File aria-hidden="true" />}
    </div>
    <div className="composer-file-name" data-kind={kind}>
      <Icon aria-hidden="true" />
      <span title={name}>{name}</span>
    </div>
    {!uploading && onPreview && <button type="button" className="composer-file-preview" disabled={disabled}
      aria-label={t(directory ? 'chat.composer.openFolder' : 'chat.composer.preview', { name })} aria-haspopup={directory ? undefined : 'dialog'} title={name}
      onClick={event => onPreview(event.currentTarget)} />}
    {onRemove && <button type="button" className="icon composer-file-remove" disabled={disabled} aria-label={t('chat.composer.remove', { name })}
      aria-describedby={uploading ? uploadingLabel : undefined} onClick={event => onRemove(event.currentTarget)}>
      <X aria-hidden="true" />
    </button>}
  </li>
}
