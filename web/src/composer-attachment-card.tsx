import { useEffect, useId, useState } from 'react'
import { AudioLines, CirclePlay, File, FileAudio, FileCode, FileImage, FileSpreadsheet, FileText, FileVideo, Folder, Globe, Presentation, X, type LucideIcon } from 'lucide-react'
import { prepareFilePreview } from './api'
import { composerAttachmentKind, type ComposerAttachmentKind } from './composer-attachments'
import { filePreviewKind } from './file-preview-types'
import type { ComposerAttachment } from './home-composer-draft'

const fileIcons: Record<ComposerAttachmentKind, LucideIcon> = {
  image: FileImage, audio: FileAudio, video: FileVideo, web: Globe, code: FileCode,
  csv: FileSpreadsheet, tsv: FileSpreadsheet, xlsx: FileSpreadsheet, pptx: Presentation,
  docx: FileText, markdown: FileText, pdf: FileText, text: FileText,
}

export function ComposerAttachmentCard({file, uploading, disabled, onPreview, onRemove}: {
  file: ComposerAttachment; uploading: boolean; disabled: boolean; onRemove: (button: HTMLButtonElement) => void
  onPreview?: (button: HTMLButtonElement) => void
}) {
  const kind = file.directory ? undefined : composerAttachmentKind(file.name, file.mime)
  const Icon = kind ? fileIcons[kind] : (file.directory ? Folder : File)
  const MediaIcon = kind === 'video' ? CirclePlay : kind === 'audio' ? AudioLines : undefined
  const uploadingLabel = useId()
  const [thumbnail, setThumbnail] = useState<string>()
  const {image, path, staged} = file

  useEffect(() => {
    if (uploading || kind !== 'image') return
    if (image) {
      const url = URL.createObjectURL(image)
      setThumbnail(url)
      return () => URL.revokeObjectURL(url)
    }
    if (staged) return
    const request = new AbortController()
    void prepareFilePreview(path, request.signal).then(grant => {
      if (!request.signal.aborted && filePreviewKind(grant.contentType) === 'image') setThumbnail(grant.url)
    }).catch(() => {})
    return () => request.abort()
  }, [image, kind, path, staged, uploading])

  return <li className="composer-file-card" data-uploading={uploading || undefined}>
    <div className="composer-file-visual">
      {uploading ? <span id={uploadingLabel} className="composer-file-uploading">正在上传…</span>
        : thumbnail ? <img src={thumbnail} alt="" loading="lazy" decoding="async" onError={() => setThumbnail(undefined)} />
        : MediaIcon ? <MediaIcon className="composer-file-media-icon" aria-hidden="true" />
        : <File aria-hidden="true" />}
    </div>
    <div className="composer-file-name" data-kind={kind}>
      <Icon aria-hidden="true" />
      <span title={file.name}>{file.name}</span>
    </div>
    {!uploading && onPreview && <button type="button" className="composer-file-preview" disabled={disabled}
      aria-label={(file.directory ? '打开文件夹 ' : '预览 ') + file.name} aria-haspopup={file.directory ? undefined : 'dialog'} title={file.name}
      onClick={event => onPreview(event.currentTarget)} />}
    <button type="button" className="icon composer-file-remove" disabled={disabled} aria-label={'移除 ' + file.name}
      aria-describedby={uploading ? uploadingLabel : undefined} onClick={event => onRemove(event.currentTarget)}>
      <X aria-hidden="true" />
    </button>
  </li>
}
