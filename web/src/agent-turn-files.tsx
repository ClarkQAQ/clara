import type { ReactNode } from 'react'
import { FileText, Image, Volume2 } from 'lucide-react'
import { download } from './api'
import { FileAttachment } from './file-preview'
import type { PreviewFile } from './file-preview-types'
import type { ChatMessage } from './rpc/clara/v1/conversations_pb'
import './agent-turn-files.css'

type Report = (error: unknown) => void

export type TurnFile = PreviewFile & { attachmentId?: string }

function readFile(value: unknown): TurnFile | undefined {
  if (!value || typeof value !== 'object' || !('path' in value) || !('name' in value)) return
  const { path, name } = value
  if (typeof path !== 'string' || !path.startsWith('/') || typeof name !== 'string' || !name) return
  const mime = 'mime' in value && typeof value.mime === 'string' ? value.mime : undefined
  const size = 'size' in value && typeof value.size === 'number' && Number.isSafeInteger(value.size) && value.size >= 0 ? value.size : undefined
  return {path, name, mime, size}
}

export function readFileMessage(message: ChatMessage) {
  if (message.role !== 'attachment') return
  try {
    const file = readFile(JSON.parse(message.text))
    return file && {...file, attachmentId: message.id.split(':').at(-1)}
  } catch {
    return undefined
  }
}

export function isTurnFileMessage(message: ChatMessage) {
  return !!readFileMessage(message)
}

export function collectTurnFiles(messages: readonly ChatMessage[]) {
  const files = new Map<string, TurnFile>()
  for (const message of messages) {
    const candidates = message.role === 'assistant' ? message.attachments.map(readFile) : [readFileMessage(message)]
    for (const file of candidates) {
      if (!file) continue
      const previous = files.get(file.path)
      files.set(file.path, {...file, mime: file.mime ?? previous?.mime, size: file.size ?? previous?.size,
        attachmentId: file.attachmentId ?? previous?.attachmentId})
    }
  }
  return [...files.values()]
}

export function turnFileHref(file: TurnFile) {
  return file.attachmentId ? 'attachment:' + file.attachmentId : undefined
}

function fileIcon(mime?: string) {
  if (mime?.startsWith('image/')) return Image
  if (mime?.startsWith('audio/')) return Volume2
  return FileText
}

export function TurnFileLink({ file, children, report }: { file: TurnFile; children: ReactNode; report: Report }) {
  const Icon = fileIcon(file.mime)
  return <button type="button" className="turn-file-link" aria-label={'下载 ' + file.name}
    onClick={() => void download(file.path, file.name).catch(report)}>
    <Icon aria-hidden="true" />{children}
  </button>
}

export function TurnFiles({ files, report, messageId, groupId, turnTarget }: {
  files: readonly TurnFile[]; report: Report; messageId?: string; groupId?: string; turnTarget?: boolean
}) {
  if (!files.length) return null
  return <section className="turn-files" aria-label="本轮发送的文件"
    data-timeline-message={messageId} data-timeline-turn={groupId} data-turn-target={turnTarget ? '' : undefined}>
    <ul className="turn-file-list message-files">
      {files.map(file => <li key={file.path} className="turn-file"><FileAttachment file={file} report={report} /></li>)}
    </ul>
  </section>
}
