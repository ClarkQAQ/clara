export type PreviewFile = {path: string; name: string; mime?: string; size?: bigint | number}

export type MediaPreviewKind = 'image' | 'audio' | 'video'
export type DocumentPreviewKind = 'text' | 'markdown' | 'csv' | 'tsv' | 'docx' | 'xlsx' | 'pptx' | 'pdf'
export type FilePreviewKind = MediaPreviewKind | DocumentPreviewKind

const documentTypes = new Map<string, DocumentPreviewKind>([
  ['text/plain', 'text'],
  ['text/markdown', 'markdown'],
  ['text/csv', 'csv'],
  ['text/tab-separated-values', 'tsv'],
  ['application/vnd.openxmlformats-officedocument.wordprocessingml.document', 'docx'],
  ['application/vnd.openxmlformats-officedocument.spreadsheetml.sheet', 'xlsx'],
  ['application/vnd.openxmlformats-officedocument.presentationml.presentation', 'pptx'],
  ['application/pdf', 'pdf'],
])

export function filePreviewKind(contentType: string): FilePreviewKind | undefined {
  const mime = contentType.split(';', 1)[0].trim().toLowerCase()
  if (mime.startsWith('image/') && mime !== 'image/svg+xml') return 'image'
  if (mime.startsWith('audio/')) return 'audio'
  if (mime.startsWith('video/')) return 'video'
  return documentTypes.get(mime)
}

export function isMediaPreview(kind: FilePreviewKind | undefined): kind is MediaPreviewKind {
  return kind === 'image' || kind === 'audio' || kind === 'video'
}

const typeLabels: Record<FilePreviewKind, string> = {
  image: '图片', audio: '音频', video: '视频', text: '文本', markdown: 'Markdown',
  csv: 'CSV', tsv: 'TSV', docx: 'Word 文档', xlsx: 'Excel 表格', pptx: 'PowerPoint 演示文稿', pdf: 'PDF',
}

export function fileTypeLabel(name: string, contentType = '') {
  const kind = filePreviewKind(contentType)
  if (kind && kind !== 'text') return typeLabels[kind]
  const extension = /\.([A-Za-z0-9]{1,12})$/.exec(name)?.[1]
  return extension?.toUpperCase() ?? (kind ? typeLabels[kind] : '文件')
}
