import { filePreviewKind, mediaPreviewHint, type FilePreviewKind } from './file-preview-types'
import type { ComposerAttachment } from './home-composer-draft'

export const maxDesktopComposerAttachments = 10

export type ComposerAttachmentKind = FilePreviewKind | 'code' | 'web'

export function composerAttachmentKind(name: string, mime = ''): ComposerAttachmentKind | undefined {
  const kind = filePreviewKind(mime)
  if (kind && kind !== 'text') return kind

  const media = mediaPreviewHint(name)
  if (media) return media
  if (/\.html?$/i.test(name)) return 'web'
  if (/\.(css|go|[cm]?jsx?|json|py|rs|sh|sql|tsx?|toml|xml|ya?ml)$/i.test(name)) return 'code'
  if (/\.(md|markdown)$/i.test(name)) return 'markdown'
  if (/\.csv$/i.test(name)) return 'csv'
  if (/\.tsv$/i.test(name)) return 'tsv'
  if (/\.docx?$/i.test(name)) return 'docx'
  if (/\.xlsx?$/i.test(name)) return 'xlsx'
  if (/\.pptx?$/i.test(name)) return 'pptx'
  if (/\.pdf$/i.test(name)) return 'pdf'
  if (/\.(log|txt)$/i.test(name)) return 'text'
  return kind
}

const imageExtensions = new Map([
  ['image/png', '.png'],
  ['image/jpeg', '.jpg'],
  ['image/gif', '.gif'],
  ['image/webp', '.webp'],
  ['image/bmp', '.bmp'],
  ['image/tiff', '.tiff'],
])

export function transferFiles(transfer: Pick<DataTransfer, 'files' | 'items'>): File[] {
  if (transfer.files.length) return Array.from(transfer.files)

  const files: File[] = []
  for (const item of transfer.items) {
    if (item.kind !== 'file') continue
    const file = item.getAsFile()
    if (file) files.push(file)
  }
  return files
}

export function composerAttachmentName(file: Pick<File, 'name' | 'type'>): string {
  const extension = imageExtensions.get(file.type.toLowerCase())
  const filename = file.name.replace(/[\\/\0]/g, '_')
  const defaultName = extension ? '图片' : '附件'
  const name = filename.trim() && filename !== '.' && filename !== '..' ? filename : defaultName
  if (!extension) return name

  const base = name.replace(/\.+$/, '') || defaultName
  return /\.[^.]+$/.test(base) ? base : base + extension
}

export function desktopComposerAttachmentBatch(files: readonly File[], attachedCount: number): {accepted: File[]; skipped: number} {
  const accepted = files.slice(0, Math.max(0, maxDesktopComposerAttachments - attachedCount))
  return {accepted, skipped: files.length - accepted.length}
}

export function composerLibraryBatch(files: readonly ComposerAttachment[], attachments: readonly Pick<ComposerAttachment, 'path'>[]) {
  const attachedPaths = new Set(attachments.map(file => file.path))
  return files.filter(file => {
    if (attachedPaths.has(file.path)) return false
    attachedPaths.add(file.path)
    return true
  })
}
