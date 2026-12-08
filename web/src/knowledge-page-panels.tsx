import { useCallback, useState } from 'react'
import { Eye } from 'lucide-react'
import { DisplayError } from './errors'
import { useErrorReporter } from './error-provider'
import { BlobMediaPreview } from './file-preview'
import { filePreviewKind, isMediaPreview, type MediaPreviewKind } from './file-preview-types'
import { downloadKnowledgeAttachment, knowledgeApi, knowledgeAttachmentHref, readKnowledgeAttachment, type PageKey } from './knowledge-api'
import { useKnowledgeCursor } from './knowledge-data'
import { DownloadIcon, FileIcon, PaperclipIcon, UploadIcon } from './openai-icons'
import type { KnowledgeAttachment } from './rpc/cloud/v1/knowledge_spaces_pb'
import { formatBytes } from './workspace'

type PanelProps = {page: PageKey; writable: boolean}

type Preview = {href: string; name: string; kind: MediaPreviewKind}

function attachmentPreviewKind(type: string) {
  if (!/^(image\/(png|jpeg|gif|webp|avif)|audio\/(mpeg|ogg|wav|mp4)|video\/(mp4|webm))$/.test(type)) return
  const kind = filePreviewKind(type)
  return isMediaPreview(kind) ? kind : undefined
}

function AttachmentPreview({file, close, report}: {file: Preview; close: () => void; report: (error: unknown) => void}) {
  const {href, kind, name} = file
  const load = useCallback(async (signal: AbortSignal) => {
    const blob = await readKnowledgeAttachment(href, signal, true)
    if (!attachmentPreviewKind(blob.type)) throw new DisplayError('无法预览此文件类型')
    return blob
  }, [href])
  return <BlobMediaPreview name={name} kind={kind} load={load}
    download={() => downloadKnowledgeAttachment(href, name)} close={close} report={report} />
}

export function PageAttachments({page,writable,files,busy,upload,copy}: PanelProps & {
  files: KnowledgeAttachment[]; busy: boolean; upload: () => void; copy: () => void
}) {
  const report = useErrorReporter()
  const [preview, setPreview] = useState<Preview>()
  return <>
    {writable && <div className="wiki-attachment-actions">
      <button type="button" className="chip wiki-icon-button" onClick={upload} disabled={busy}><UploadIcon />上传</button>
      <button type="button" className="chip wiki-icon-button" onClick={copy} disabled={busy}><FileIcon />从资料库添加</button>
    </div>}
    <ul className="wiki-attachment-list">{files.map(file => {
      const href = knowledgeAttachmentHref(page, file.id)
      const kind = attachmentPreviewKind(file.contentType)
      return <li key={file.id}>
        <PaperclipIcon /><div><strong>{file.name}</strong><small>{formatBytes(BigInt(file.size ?? 0))}</small></div>
        {kind && <button type="button" className="icon" aria-label={'预览 ' + file.name} onClick={event => {
          event.currentTarget.focus({preventScroll: true})
          setPreview({href, name: file.name, kind})
        }}><Eye /></button>}
        <button type="button" className="icon" aria-label={'下载 ' + file.name}
          onClick={() => void downloadKnowledgeAttachment(href, file.name).catch(report)}><DownloadIcon /></button>
      </li>
    })}</ul>
    {!files.length && <p className="subtle">暂无附件</p>}
    {preview && <AttachmentPreview file={preview} close={() => setPreview(undefined)} report={report} />}
  </>
}

export function ChildPages({page,navigate}: {page:PageKey; navigate:(page:PageKey) => void}) {
  const children = useKnowledgeCursor(page.pageId, async (cursor,signal) => {
    const result = await knowledgeApi.listPages({spaceId:page.spaceId,parentId:page.pageId,cursor}, {signal})
    return {items:result.pages,cursor:result.nextCursor}
  })
  return <>
    <ul className="wiki-attachment-list">{children.items.map(child => <li key={child.id}>
      <FileIcon /><button type="button" className="plain" onClick={() => navigate({spaceId:page.spaceId,pageId:child.id})}>{child.title}</button>
    </li>)}</ul>
    {children.busy && <p className="subtle" role="status">正在读取子页…</p>}
    {!children.busy && !children.error && !children.items.length && <p className="subtle">暂无子页</p>}
    {children.error && <button className="chip" type="button" onClick={() => void children.refresh()}>重试</button>}
    {children.cursor && <button className="chip" type="button" disabled={children.busy} onClick={children.more}>加载更多</button>}
  </>
}
