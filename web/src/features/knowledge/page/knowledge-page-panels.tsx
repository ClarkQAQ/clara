import { Eye } from 'lucide-react'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { downloadKnowledgeAttachment, knowledgeAttachmentHref, previewKnowledgeAttachment, type PageKey } from '../knowledge-api'
import { DownloadIcon, FileIcon, PaperclipIcon, UploadIcon } from '../../../shared/ui/openai-icons'
import type { KnowledgeAttachment } from '../../../rpc/cloud/v1/knowledge_spaces_pb'
import { formatBytes } from '../../../shared/lib/format-bytes'

type PanelProps = {page: PageKey; writable: boolean}

export function PageAttachments({page,writable,files,busy,upload,copy}: PanelProps & {
  files: KnowledgeAttachment[]; busy: boolean; upload: () => void; copy: () => void
}) {
  const report = useErrorReporter()
  return <>
    {writable && <div className="wiki-attachment-actions">
      <button type="button" className="chip wiki-icon-button" onClick={upload} disabled={busy}><UploadIcon />上传</button>
      <button type="button" className="chip wiki-icon-button" onClick={copy} disabled={busy}><FileIcon />从资料库添加</button>
    </div>}
    <ul className="wiki-attachment-list">{files.map(file => {
      const href = knowledgeAttachmentHref(page, file.id)
      return <li key={file.id}>
        <PaperclipIcon /><div><strong>{file.name}</strong><small>{formatBytes(BigInt(file.size ?? 0))}</small></div>
        <button type="button" className="icon" aria-label={'预览 ' + file.name} onClick={event => {
          event.currentTarget.focus({preventScroll: true})
          void previewKnowledgeAttachment(href).catch(report)
        }}><Eye /></button>
        <button type="button" className="icon" aria-label={'下载 ' + file.name}
          onClick={() => void downloadKnowledgeAttachment(href, file.name).catch(report)}><DownloadIcon /></button>
      </li>
    })}</ul>
    {!files.length && <p className="subtle">暂无附件</p>}
  </>
}
