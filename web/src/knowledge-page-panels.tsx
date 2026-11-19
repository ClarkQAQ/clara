import { useState } from 'react'
import { Download, Eye, File, FileText, History, Paperclip, Plus, Reply, X } from 'lucide-react'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { downloadKnowledgeAttachment, knowledgeApi, knowledgeAttachmentHref, readKnowledgeAttachment, type PageKey } from './knowledge-api'
import { useKnowledgeCursor } from './knowledge-data'
import { knowledgeDate } from './knowledge-spaces'
import Markdown from './markdown'
import type { KnowledgeAttachment, KnowledgePage, KnowledgePageVersion } from './rpc/clara/v1/knowledge_spaces_pb'
import { formatBytes } from './workspace'

type PanelProps = {page: PageKey; writable: boolean}

export function PageComments({page,writable,accountId}: PanelProps & {accountId: string}) {
  const report = useErrorReporter()
  const comments = useKnowledgeCursor(page.pageId, async (cursor,signal) => {
    const result = await knowledgeApi.listPageComments({...page,cursor}, {signal})
    return {items:result.comments,cursor:result.nextCursor}
  })
  const [body,setBody] = useState('')
  const [reply,setReply] = useState({id:'',author:''})
  const [busy,setBusy] = useState(false)
  const roots = new Set(comments.items.filter(item => !item.parentId).map(item => item.id))
  const ordered = comments.items.filter(item => !item.parentId || !roots.has(item.parentId)).flatMap(item =>
    [item, ...comments.items.filter(reply => reply.parentId === item.id)])
  return <>
    <ol className="wiki-comment-list">{ordered.map(item => <li key={item.id} data-reply={!!item.parentId}>
      <div><strong>{item.author}</strong><small>{knowledgeDate(item.createdAt)}</small></div>
      <p>{item.body}</p>
      <div className="wiki-comment-actions">
        {!item.parentId && !item.resolved && <button className="chip wiki-icon-button" type="button" onClick={() => setReply({id:item.id,author:item.author})}><Reply />回复</button>}
        {!item.parentId && (writable || item.authorId === accountId) && <button className="chip" type="button" onClick={async () => {
          try {await knowledgeApi.resolvePageComment({...page,commentId:item.id,resolved:!item.resolved});void comments.refresh()}
          catch(reason) {report(reason)}
        }}>{item.resolved ? '重新打开' : '标为已解决'}</button>}
        {item.resolved && <small className="subtle">已解决</small>}
      </div>
    </li>)}</ol>
    {!comments.busy && !comments.error && !comments.items.length && <p className="subtle">暂无讨论</p>}
    {comments.busy && <p role="status" className="subtle">正在读取讨论…</p>}
    {comments.error && <button className="chip" onClick={() => void comments.refresh()}>重试</button>}
    {comments.cursor && <button disabled={comments.busy} className="chip" onClick={comments.more}>加载更多</button>}
    <form className="work-form wiki-comment-form" onSubmit={async event => {
      event.preventDefault()
      if (busy || !body.trim()) return
      setBusy(true)
      try {
        await knowledgeApi.addPageComment({...page,parentId:reply.id,body:body.trim()})
        setBody('')
        setReply({id:'',author:''})
        void comments.refresh()
      } catch (reason) {report(reason)} finally {setBusy(false)}
    }}>
      {!!reply.id && <div className="wiki-comment-reply">回复 {reply.author}<button type="button" className="icon" aria-label="取消回复" onClick={() => setReply({id:'',author:''})}><X /></button></div>}
      <label>撰写评论<textarea rows={3} value={body} disabled={busy} maxLength={4000} onChange={event => setBody(event.target.value)} /></label>
      <button className="primary" disabled={!body.trim() || busy}>发表评论</button>
    </form>
  </>
}

export function PageVersions({page,writable,revision,dirty,updated}: PanelProps & {
  revision:bigint; dirty:boolean; updated: (page: KnowledgePage) => void
}) {
  const report = useErrorReporter()
  const versions = useKnowledgeCursor(page.pageId + ':' + revision, async (cursor,signal) => {
    const result = await knowledgeApi.listPageVersions({...page,cursor}, {signal})
    return {items:result.versions,cursor:result.nextCursor}
  })
  const [preview,setPreview] = useState<KnowledgePageVersion>()
  const [confirm,setConfirm] = useState<ConfirmActionOptions>()
  return <>
    <ul className="wiki-version-list">{versions.items.map(item => <li key={String(item.revision)}>
      <History /><div><strong>版本 {String(item.revision)}</strong><small>{[knowledgeDate(item.createdAt),item.author].filter(Boolean).join(' · ')}</small></div>
      <button type="button" className="icon" title="预览版本" aria-label={'预览版本 ' + item.revision} onClick={() => setPreview(item)}><Eye /></button>
      {writable && item.revision !== revision && <button className="chip" type="button" disabled={dirty} onClick={() => setConfirm({
        title:'恢复页面版本',label:'恢复此版本',description:`将版本 ${item.revision} 的正文恢复为当前内容。此操作会产生新版本。`,
        run:async () => {
          const result = await knowledgeApi.restorePageVersion({...page,revision:item.revision,baseRevision:revision,operationId:crypto.randomUUID()})
          updated(result)
          setPreview(undefined)
        },
      })}>恢复</button>}
    </li>)}</ul>
    {versions.busy && <p className="subtle" role="status">正在读取版本…</p>}
    {versions.error && <button className="chip" type="button" onClick={() => void versions.refresh()}>重试</button>}
    {!versions.busy && !versions.error && !versions.items.length && <p className="subtle">暂无历史版本</p>}
    {versions.cursor && <button className="chip" type="button" disabled={versions.busy} onClick={versions.more}>加载更多</button>}
    {preview && <Dialog title={'版本 ' + preview.revision} close={() => setPreview(undefined)} className="wiki-source-dialog">
      <div className="wiki-revision-preview wiki-prose"><Markdown text={preview.markdown} report={report} /></div>
    </Dialog>}
    {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
  </>
}

type Preview = {url: string; type: string; name: string}

export function PageAttachments({page,writable,files,busy,upload,copy}: PanelProps & {
  files: KnowledgeAttachment[]; busy: boolean; upload: () => void; copy: () => void
}) {
  const report = useErrorReporter()
  const [preview, setPreview] = useState<Preview>()
  const [loading,setLoading] = useState('')
  const previewable = (type: string) => /^(image\/(png|jpeg|gif|webp|avif)|audio\/(mpeg|ogg|wav|mp4)|video\/(mp4|webm))$/.test(type)
  return <>
    {writable && <div className="wiki-attachment-actions">
      <button type="button" className="chip wiki-icon-button" onClick={upload} disabled={busy}><Plus />上传</button>
      <button type="button" className="chip wiki-icon-button" onClick={copy} disabled={busy}><File />从资料库添加</button>
    </div>}
    <ul className="wiki-attachment-list">{files.map(file => <li key={file.id}>
      <Paperclip /><div><strong>{file.name}</strong><small>{formatBytes(BigInt(file.size ?? 0))}</small></div>
      {previewable(file.contentType) && <button type="button" className="icon" aria-label={'预览 ' + file.name} disabled={!!loading}
        onClick={async () => {
          setLoading(file.id)
          try {
            const blob = await readKnowledgeAttachment(knowledgeAttachmentHref(page,file.id),undefined,true)
            if (!previewable(blob.type)) throw new Error('无法预览此文件类型')
            if (preview) URL.revokeObjectURL(preview.url)
            setPreview({url:URL.createObjectURL(blob),type:blob.type,name:file.name})
          } catch(reason) {report(reason)} finally {setLoading('')}
        }}><Eye /></button>}
      <button type="button" className="icon" aria-label={'下载 ' + file.name} onClick={() => {
        void downloadKnowledgeAttachment(knowledgeAttachmentHref(page,file.id),file.name).catch(report)
      }}><Download /></button>
    </li>)}</ul>
    {!files.length && <p className="subtle">暂无附件</p>}
    {preview && <Dialog title={preview.name} close={() => {URL.revokeObjectURL(preview.url);setPreview(undefined)}} className="wiki-media-dialog">
      {preview.type.startsWith('image/') ? <img src={preview.url} alt={preview.name} /> :
        preview.type.startsWith('audio/') ? <audio src={preview.url} controls /> : <video src={preview.url} controls />}
    </Dialog>}
  </>
}

export function ChildPages({page,navigate}: {page:PageKey; navigate:(page:PageKey) => void}) {
  const children = useKnowledgeCursor(page.pageId, async (cursor,signal) => {
    const result = await knowledgeApi.listPages({spaceId:page.spaceId,parentId:page.pageId,cursor}, {signal})
    return {items:result.pages,cursor:result.nextCursor}
  })
  return <>
    <ul className="wiki-attachment-list">{children.items.map(child => <li key={child.id}>
      <FileText /><button type="button" className="plain" onClick={() => navigate({spaceId:page.spaceId,pageId:child.id})}>{child.title}</button>
    </li>)}</ul>
    {children.busy && <p className="subtle" role="status">正在读取子页…</p>}
    {!children.busy && !children.error && !children.items.length && <p className="subtle">暂无子页</p>}
    {children.error && <button className="chip" type="button" onClick={() => void children.refresh()}>重试</button>}
    {children.cursor && <button className="chip" type="button" disabled={children.busy} onClick={children.more}>加载更多</button>}
  </>
}
