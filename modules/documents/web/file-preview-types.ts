import { t } from '../../../web/src/shared/i18n'
export type PreviewFile = {sendType?: string; path: string; name: string; directory?: boolean; mime?: string; size?: bigint | number}

export type MediaPreviewKind = 'image' | 'audio' | 'video'
export type DocumentPreviewKind = 'text' | 'markdown' | 'csv' | 'tsv' | 'docx' | 'xlsx' | 'pptx' | 'pdf'
export type FilePreviewKind = MediaPreviewKind | DocumentPreviewKind

const documentTypes = new Map<string, DocumentPreviewKind>([
  ['text/markdown', 'markdown'],
  ['text/x-markdown', 'markdown'],
  ['text/csv', 'csv'],
  ['text/tab-separated-values', 'tsv'],
  ['application/vnd.openxmlformats-officedocument.wordprocessingml.document', 'docx'],
  ['application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', 'xlsx'],
  ['application/vnd.openxmlformats-officedocument.presentationml.presentation', 'pptx'],
  ['application/pdf', 'pdf'],
])

function mimeType(contentType: string) {
  return contentType.split(';', 1)[0].trim().toLowerCase()
}

export function isHTMLFile(file: PreviewFile, contentType?: string): boolean {
  if (file.directory) return false
  if (contentType !== undefined) {
    const mime = mimeType(contentType)
    if (mime === 'text/html') return true
    if (mime !== 'text/plain') return false
  }
  return /\.html?$/i.test(file.name) || mimeType(file.mime ?? '') === 'text/html'
}

export function filePreviewKind(contentType: string): FilePreviewKind | undefined {
  const mime = mimeType(contentType)
  if (mime.startsWith('image/') && mime !== 'image/svg+xml') return 'image'
  if (mime.startsWith('audio/')) return 'audio'
  if (mime.startsWith('video/')) return 'video'
  return documentTypes.get(mime) ?? (mime.startsWith('text/') ? 'text' : undefined)
}

export function isMediaPreview(kind: FilePreviewKind | undefined): kind is MediaPreviewKind {
  return kind === 'image' || kind === 'audio' || kind === 'video'
}

export function mediaPreviewHint(name: string, mime = ''): MediaPreviewKind | undefined {
  const kind = filePreviewKind(mime)
  if (isMediaPreview(kind)) return kind
  if (/\.(avif|bmp|gif|heic|heif|ico|jpe?g|png|webp)$/i.test(name)) return 'image'
  if (/\.(aac|aiff?|flac|m4a|mp3|oga|ogg|opus|wav|weba)$/i.test(name)) return 'audio'
  if (/\.(avi|m4v|mkv|mov|mp4|mpeg|mpg|ogv|webm)$/i.test(name)) return 'video'
}

const typeLabels: Record<FilePreviewKind, string> = {
  get image() { return t('documents.image') }, get audio() { return t('documents.audio') }, get video() { return t('documents.video') }, get text() { return t('documents.text') }, markdown: 'Markdown',
  csv: 'CSV', tsv: 'TSV', get docx() { return t('documents.word') }, get xlsx() { return t('documents.excel') }, get pptx() { return t('documents.powerpoint') }, pdf: 'PDF',
}

export function fileTypeLabel(name: string, contentType = '') {
  const kind = filePreviewKind(contentType)
  if (kind && kind !== 'text') return typeLabels[kind]
  const extension = /\.([A-Za-z0-9]{1,12})$/.exec(name)?.[1]
  return extension?.toUpperCase() ?? (kind ? typeLabels[kind] : t('documents.file'))
}
