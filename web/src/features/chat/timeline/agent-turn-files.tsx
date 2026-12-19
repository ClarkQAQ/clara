import { useContext, type ReactNode } from 'react'
import { FileText, Folder, Image, Volume2 } from 'lucide-react'
import { openLibraryFilePath, openLibraryFolderPath } from '../../library/library-nodes'
import { isHTMLFile, type PreviewFile } from '../../documents/file-preview-types'
import { ReplyControls } from '../messages/reply-controls'
import type { ChatMessage } from '../../../rpc/cloud/v1/conversations_pb'
import './agent-turn-files.css'

type Report = (error: unknown) => void

export type TurnFile = PreviewFile & { attachmentId: string; canvasId?: string }

export function attachmentCanvasId(message: ChatMessage) {
  return message.role === 'assistant' && message.attachment && isHTMLFile(message.attachment) ? message.id : undefined
}

export function collectTurnFiles(messages: readonly ChatMessage[], timeline: ReadonlyMap<string, ChatMessage>) {
  const files: TurnFile[] = []
  for (const message of messages) {
    if (!message.attachment) continue
    const attachmentId = message.id.slice(message.id.lastIndexOf(':') + 1)
    const canvasId = timeline.has(message.id) ? attachmentCanvasId(message) : undefined
    files.push({...message.attachment, attachmentId, canvasId})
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
  const controls = useContext(ReplyControls)
  const Icon = file.directory ? Folder : fileIcon(file.mime)
  function open() {
    if (file.canvasId && controls) {
      controls.expand(file.canvasId)
      return
    }
    const view = file.directory ? openLibraryFolderPath : openLibraryFilePath
    void view(file.path).catch(report)
  }
  return <button type="button" className="turn-file-link" aria-label={(file.directory ? '打开文件夹 ' : '预览 ') + file.name}
    onClick={open}>
    <Icon aria-hidden="true" />{children}
  </button>
}
