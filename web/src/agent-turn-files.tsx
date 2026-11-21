import { useEffect, useState, type ReactNode } from 'react'
import { Download, Eye, FileText, Image, Volume2 } from 'lucide-react'
import { download, fileRequest } from './api'
import type { ChatMessage } from './rpc/clara/v1/conversations_pb'
import { TooltipButton } from './tooltip'
import { Dialog } from './workspace'
import './agent-turn-files.css'

type Report = (error: unknown) => void

export type TurnFile = { path: string; name: string; mime?: string; attachmentId?: string }

function readFile(value: unknown): TurnFile | undefined {
  if (!value || typeof value !== 'object' || !('path' in value) || !('name' in value)) return
  const { path, name } = value
  if (typeof path !== 'string' || !path.startsWith('/') || typeof name !== 'string' || !name) return
  return { path, name, mime: 'mime' in value && typeof value.mime === 'string' ? value.mime : undefined }
}

function readFileMessage(message: ChatMessage) {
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
      files.set(file.path, {...file, mime: file.mime ?? previous?.mime, attachmentId: file.attachmentId ?? previous?.attachmentId})
    }
  }
  return [...files.values()]
}

export function turnFileHref(file: TurnFile) {
  return file.attachmentId ? 'attachment:' + file.attachmentId : undefined
}

const previewTypes = new Map([
  ['image/png', 'image/png'], ['image/jpeg', 'image/jpeg'], ['image/gif', 'image/gif'], ['image/webp', 'image/webp'],
  ['audio/wave', 'audio/wav'], ['audio/wav', 'audio/wav'], ['audio/x-wav', 'audio/wav'],
])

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

function TurnFilePreview({ file, mime, close, report }: { file: TurnFile; mime: string; close: () => void; report: Report }) {
  const [url, setURL] = useState('')
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const request = new AbortController()
    let preview = ''
    void fileRequest(file.path, { signal: request.signal }).then(async response => {
      if (!response.ok) throw new Error('无法读取文件预览')
      const body = await response.blob()
      if (request.signal.aborted) return
      preview = URL.createObjectURL(body.slice(0, body.size, mime))
      setURL(preview)
    }).catch(() => {
      if (!request.signal.aborted) setFailed(true)
    })
    return () => {
      request.abort()
      if (preview) URL.revokeObjectURL(preview)
    }
  }, [file.path, mime])
  return <Dialog title={file.name} className="turn-file-preview" close={close}>
    {failed ? <p role="status">无法预览此文件</p> : !url ? <p role="status">正在加载预览…</p> :
      mime.startsWith('image/') ? <img src={url} alt={file.name} onError={() => setFailed(true)} /> :
        <audio src={url} controls onError={() => setFailed(true)} />}
    <button type="button" className="chip" onClick={() => void download(file.path, file.name).catch(report)}>
      <Download aria-hidden="true" />下载文件
    </button>
  </Dialog>
}

export function TurnFiles({ files, report, messageId, groupId, turnTarget }: {
  files: readonly TurnFile[]; report: Report; messageId?: string; groupId?: string; turnTarget?: boolean
}) {
  const [previewPath, setPreviewPath] = useState('')
  const preview = previewPath ? files.find(file => file.path === previewPath) : undefined
  const mime = preview?.mime && previewTypes.get(preview.mime)
  if (!files.length) return null
  return <section className="turn-files" aria-label="本轮发送的文件"
    data-timeline-message={messageId} data-timeline-turn={groupId} data-turn-target={turnTarget ? '' : undefined}>
    <ul className="turn-file-list message-files">
      {files.map(file => {
        const Icon = fileIcon(file.mime)
        return <li key={file.path} className="turn-file">
          <button type="button" className="turn-file-download" aria-label={'下载 ' + file.name} title={file.name}
            onClick={() => void download(file.path, file.name).catch(report)}>
            <Icon aria-hidden="true" /><span>{file.name}</span>
          </button>
          {file.mime && previewTypes.has(file.mime) &&
            <TooltipButton className="icon turn-file-peek" label={'预览 ' + file.name} onClick={() => setPreviewPath(file.path)}>
              <Eye aria-hidden="true" />
            </TooltipButton>}
        </li>
      })}
    </ul>
    {preview && mime && <TurnFilePreview key={preview.path} file={preview} mime={mime} close={() => setPreviewPath('')} report={report} />}
  </section>
}
