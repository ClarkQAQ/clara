import type { ReactNode } from 'react'
import { FileText, Folder, Image, Volume2 } from 'lucide-react'
import { openLibraryFilePath, openLibraryFolderPath } from './library-nodes'
import type { PreviewFile } from './file-preview-types'
import type { ChatMessage } from './rpc/cloud/v1/conversations_pb'
import './agent-turn-files.css'

type Report = (error: unknown) => void

export type TurnFile = PreviewFile & { attachmentId: string }

export function collectTurnFiles(messages: readonly ChatMessage[]) {
  const files: TurnFile[] = []
  for (const message of messages) {
    if (!message.attachment) continue
    const attachmentId = message.id.slice(message.id.lastIndexOf(':') + 1)
    files.push({...message.attachment, attachmentId})
  }
  return files
}

export function turnFileHref(file: TurnFile) {
  return 'attachment:' + file.attachmentId
}

function fileIcon(mime?: string) {
  if (mime?.startsWith('image/')) return Image
  if (mime?.startsWith('audio/')) return Volume2
  return FileText
}

export function TurnFileLink({ file, children, report }: { file: TurnFile; children: ReactNode; report: Report }) {
  const Icon = file.directory ? Folder : fileIcon(file.mime)
  const open = file.directory ? openLibraryFolderPath : openLibraryFilePath
  return <button type="button" className="turn-file-link" aria-label={(file.directory ? '打开文件夹 ' : '预览 ') + file.name}
    onClick={() => void open(file.path).catch(report)}>
    <Icon aria-hidden="true" />{children}
  </button>
}
