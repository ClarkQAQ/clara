import type { ComposerAttachment } from './home-composer-draft'

export const maxDesktopComposerAttachments = 10

const imageExtensions = new Map([
  ['image/png', '.png'],
  ['image/jpeg', '.jpg'],
  ['image/gif', '.gif'],
  ['image/webp', '.webp'],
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

export function composerLibraryBatch(paths: readonly string[], attachments: readonly Pick<ComposerAttachment, 'path'>[]) {
  const attachedPaths = new Set(attachments.map(file => file.path))
  return [...new Set(paths)].filter(path => !attachedPaths.has(path))
    .map(path => ({path, name: path.split('/').at(-1) || path}))
}
