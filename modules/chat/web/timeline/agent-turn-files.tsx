import { t } from '../../../../web/src/shared/i18n'
import { useContext, type ReactNode } from 'react'
import { FileText, Folder, Image, Volume2 } from 'lucide-react'
import { isHTMLFile, type PreviewFile } from '@clara/documents/web/file-preview-types'
import { ReplyControls } from '../messages/reply-controls'
import type { ChatMessage } from '../../../../web/src/rpc/cloud/v1/conversations_pb'
import './agent-turn-files.css'

export type TurnFile = PreviewFile & { attachmentId: string; canvasId?: string }

export function attachmentCanvasId(message: ChatMessage) {
  return message.role === 'assistant' && message.attachment && isHTMLFile(message.attachment) ? message.id : undefined
}

export function collectTurnFiles(messages: readonly ChatMessage[], timeline: ReadonlyMap<string, ChatMessage>) {
  const files: TurnFile[] = []
  for (const message of messages) {
    if (!message.attachment) continue
    const attachmentId = message.attachment.linkId || message.id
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

export function TurnFileLink({ file, children, open }: { file: TurnFile; children: ReactNode; open: (source: HTMLElement) => void }) {
  const controls = useContext(ReplyControls)
  const Icon = file.directory ? Folder : fileIcon(file.mime)
  return <button type="button" className="turn-file-link" aria-label={t(file.directory ? 'chat.composer.openFolder' : 'chat.composer.preview', { name: file.name })}
    onClick={event => {
      if (file.canvasId && controls) controls.expand(file.canvasId)
      else open(event.currentTarget)
    }}>
    <Icon aria-hidden="true" />{children}
  </button>
}
