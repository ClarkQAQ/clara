import { lazy, Suspense, useEffect, useEffectEvent, useRef, useState, type FormEvent } from 'react'
import { ArrowLeft, ChevronRight, FileDown, FileText, History, Link2, MessageSquare, Paperclip, Plus, Settings, Sparkles, Trash2, X } from 'lucide-react'
import { Code, ConnectError } from '@connectrpc/connect'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { knowledgeApi, uploadKnowledgeAttachment, type KnowledgeSelection } from './knowledge-api'
import { PageAgent } from './knowledge-agent'
import type { KnowledgeEditorHandle, WikiSyncStatus } from './knowledge-editor'
import { ChildPages, PageAttachments, PageComments, PageVersions } from './knowledge-page-panels'
import { KnowledgePicker } from './knowledge-picker'
import { knowledgePath, knowledgeRoute, setPendingKnowledgeEdits, type KnowledgeRoute } from './knowledge-route'
import { KnowledgeLink } from './knowledge-spaces'
import { usePanel } from './panels'
import type { KnowledgeAttachment, KnowledgePage, KnowledgeSpace } from './rpc/clara/v1/knowledge_spaces_pb'
import { FilePicker } from './workspace'

const KnowledgeEditor = lazy(() => import('./knowledge-editor'))
type Navigate = (route: KnowledgeRoute) => void

export function PageForm({spaceId,parent,existing,revision,close,saved}: {
  spaceId: string; parent?: {id:string;title:string}; existing?: KnowledgePage; revision?:bigint;
  close: () => void; saved: (page: KnowledgePage) => void
}) {
  const report = useErrorReporter()
  const [title,setTitle] = useState(existing?.title ?? '')
  const [description,setDescription] = useState(existing?.description ?? '')
  const [tags,setTags] = useState(existing?.tags.join(', ') ?? '')
  const [parentId,setParentId] = useState(existing?.parentId ?? parent?.id ?? '')
  const [parentTitle,setParentTitle] = useState(parent?.title ?? '')
  const [picker,setPicker] = useState(false)
  const [busy,setBusy] = useState(false)

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!title.trim() || busy) return
    setBusy(true)
    try {
      const meta = {spaceId,parentId,title:title.trim(),description:description.trim(),tags:tags.split(/[,，]/).map(tag => tag.trim()).filter(Boolean)}
      const page = existing ? await knowledgeApi.updatePage({...meta,pageId:existing.id,baseRevision:revision}) : await knowledgeApi.createPage(meta)
      saved(page)
    } catch (reason) {report(reason)} finally {setBusy(false)}
  }

  function pick(item: KnowledgeSelection) {
    setParentId(item.pageId)
    setParentTitle(item.title)
  }

  return <Dialog title={existing ? '页面设置' : parent ? '新建子页面' : '新建页面'} close={close} closeDisabled={busy}>
    <form className="work-form" onSubmit={event => void submit(event)}>
      <label>页面名称<input value={title} required autoFocus maxLength={160} disabled={busy} onChange={event => setTitle(event.target.value)} /></label>
      <label>页面摘要<textarea value={description} rows={3} maxLength={1000} disabled={busy} onChange={event => setDescription(event.target.value)} /></label>
      <label>标签<input value={tags} placeholder="用逗号分隔" disabled={busy} onChange={event => setTags(event.target.value)} /></label>
      {existing && <div className="wiki-location-field">
        <span>页面位置</span><small className="subtle">{parentId ? parentTitle || '上级页面' : '空间根目录'}</small>
        <button type="button" className="chip" onClick={() => setPicker(true)} disabled={busy}>选择上级页面</button>
        {parentId && <button type="button" className="chip" disabled={busy} onClick={() => {setParentId('');setParentTitle('')}}>移到根目录</button>}
      </div>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy || !title.trim()}>{busy ? '正在保存…' : existing ? '保存设置' : '创建页面'}</button>
      </div>
    </form>
    {picker && <KnowledgePicker title="选择上级页面" spaceId={spaceId} exclude={existing?.id} pick={pick} close={() => setPicker(false)} />}
  </Dialog>
}

type Pane = 'children' | 'discussion' | 'history' | 'attachments' | 'agent'
const panels = [
  ['agent','页面 Agent',Sparkles],['discussion','讨论',MessageSquare],['history','历史版本',History],['attachments','附件',Paperclip],['children','子页面',FileText],
] as const

export function KnowledgePageView({space,pageId,navigate,accountId}: {
  space: KnowledgeSpace; pageId: string; navigate: Navigate; accountId: string
}) {
  const key = {spaceId:space.id,pageId}
  const {data,busy,error} = usePanel(signal => knowledgeApi.getPage(key,{signal}))
  const [updated,setUpdated] = useState<KnowledgePage>()
  const [role,setRole] = useState(space.role)
  const [revoked,setRevoked] = useState(false)
  const [reloading,setReloading] = useState(false)
  const [editorGeneration,setEditorGeneration] = useState(0)
  const [settings,setSettings] = useState(false)
  const [child,setChild] = useState(false)
  const [confirm,setConfirm] = useState<ConfirmActionOptions>()
  const [pane,setPane] = useState<Pane>()
  const [files,setFiles] = useState<KnowledgeAttachment[]>([])
  const [filePicker,setFilePicker] = useState(false)
  const [references,setReferences] = useState(false)
  const [imagesOnly,setImagesOnly] = useState(false)
  const [uploadBusy,setUploadBusy] = useState(false)
  const [copied,setCopied] = useState(false)
  const uploader = useRef<HTMLInputElement>(null)
  const editor = useRef<KnowledgeEditorHandle>(null)
  const accessRequest = useRef<AbortController>(null)
  const addInline = useRef(false)
  const report = useErrorReporter()
  const [sync,setSync] = useState<WikiSyncStatus>()
  const page = updated ?? data
  const writable = role === 'owner' || role === 'editor'
  const connected = sync?.connection === 'live'
  const checkRole = useEffectEvent(() => { if (role !== 'owner') void reloadAccess(false) })

  useEffect(() => () => accessRequest.current?.abort(),[])
  useEffect(() => {
    if (connected && !revoked) checkRole()
  }, [connected,revoked])

  useEffect(() => {
    setPendingKnowledgeEdits(!!sync?.dirty && !revoked)
    return () => setPendingKnowledgeEdits(false)
  }, [sync?.dirty,revoked])

  useEffect(() => {
    if (pane !== 'attachments' || revoked) return
    const controller = new AbortController()
    void knowledgeApi.listAttachments({spaceId:space.id,pageId},{signal:controller.signal}).then(result => {
      if (!controller.signal.aborted) setFiles(result.attachments)
    }).catch(reason => {if (!controller.signal.aborted) handleError(reason)})
    return () => controller.abort()
  }, [pane, revoked, space.id, pageId])

  useEffect(() => {
    if (!sync?.dirty || revoked) return
    const beforeUnload = (event: BeforeUnloadEvent) => {event.preventDefault();event.returnValue=''}
    window.addEventListener('beforeunload',beforeUnload)
    return () => window.removeEventListener('beforeunload',beforeUnload)
  }, [sync?.dirty,revoked])

  function handleError(reason: unknown) {
    if ([Code.NotFound,Code.PermissionDenied,Code.Unauthenticated].includes(ConnectError.from(reason).code)) void reloadAccess(true)
    else report(reason)
  }

  async function reloadAccess(force: boolean) {
    accessRequest.current?.abort()
    const controller = new AbortController()
    accessRequest.current = controller
    const {signal} = controller
    if (force) {
      setRevoked(true)
      setReloading(true)
    }
    try {
      const current = await knowledgeApi.getSpace({spaceId:space.id},{signal})
      if (!force && current.role === role) return
      const snapshot = await knowledgeApi.getPage(key,{signal})
      if (signal.aborted) return
      setRole(current.role)
      setUpdated(snapshot)
      setEditorGeneration(value => value + 1)
      setSync(undefined)
      setRevoked(false)
    } catch (reason) {
      if (signal.aborted) return
      if ([Code.NotFound,Code.PermissionDenied,Code.Unauthenticated].includes(ConnectError.from(reason).code)) setRevoked(true)
      else if (force) report(reason)
    } finally {
      if (!signal.aborted && force) setReloading(false)
    }
  }

  function chooseFile(inline: boolean, image = false) {
    addInline.current = inline
    if (!uploader.current) return
    uploader.current.accept = image ? 'image/png,image/jpeg,image/webp,image/gif,image/avif' : ''
    setImagesOnly(image)
    uploader.current.click()
  }

  async function attach(save: () => Promise<KnowledgeAttachment>) {
    if (uploadBusy) return
    setUploadBusy(true)
    try {
      const file = await save()
      setFiles(previous => [...previous.filter(item => item.id !== file.id),file])
      if (addInline.current) editor.current?.insertAttachment(file)
    } catch(reason) {handleError(reason)} finally {setUploadBusy(false)}
  }

  function downloadMarkdown() {
    if (!page) return
    const blob = new Blob([editor.current?.markdown() ?? page.markdown],{type:'text/markdown;charset=utf-8'})
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = page.title.replaceAll(/[\\/]+/g,'-') + '.md'
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(url),30_000)
  }

  function remove() {
    if (!page) return
    setConfirm({
      title:'将页面移到回收站',description:`将「${page.title}」移到此空间的回收站？请先移动或删除子页面。`,label:'移到回收站',danger:true,
      run:async () => {
        await knowledgeApi.deletePage(key)
        navigate({spaceId:space.id,pageId:page.parentId || undefined})
      },
    })
  }

  const crumbs = <div className="wiki-crumb">
    <KnowledgeLink route={{spaceId:space.id}} navigate={navigate}><ArrowLeft />{space.name}</KnowledgeLink>
    {page?.parentId && !revoked && <><ChevronRight /><KnowledgeLink route={{spaceId:space.id,pageId:page.parentId}} navigate={navigate}>上级页面</KnowledgeLink></>}
  </div>
  if (!page || revoked) return <section className="knowledge-screen">{crumbs}
    {(busy && !revoked) || reloading ? <p role="status" className="subtle">正在读取页面…</p> : <>
      <h1>无法访问此页面</h1>
      <p>{revoked ? '页面已移除，或你的访问权限已变更。' : error}</p>
      <button className="chip" onClick={() => void reloadAccess(true)}>重新读取</button>
    </>}
  </section>

  const activePanel = panels.find(([id]) => id === pane)
  const revision = sync?.revision ?? page.revision
  const dirty = !!sync?.dirty
  return <section className="knowledge-screen wiki-page-screen" aria-label={page.title}>
    {crumbs}
    <div className="wiki-page-header">
      <div><h1>{page.title}</h1>{page.description && <p>{page.description}</p>}
        {!!page.tags.length && <ul className="wiki-tags" aria-label="页面标签">{page.tags.map(tag => <li key={tag}>{tag}</li>)}</ul>}
      </div>
      <div className="wiki-entry-actions">
        <button className="chip wiki-icon-button" onClick={() => {
          void navigator.clipboard.writeText(new URL(knowledgePath({spaceId:space.id,pageId}),location.origin).href).then(() => setCopied(true),report)
        }}><Link2 />{copied ? '链接已复制' : '复制链接'}</button>
        <button className="icon" aria-label="下载 Markdown" title="下载 Markdown" onClick={downloadMarkdown}><FileDown /></button>
        {writable && <>
          <button className="icon" aria-label="页面设置" title="页面设置" disabled={dirty} onClick={() => setSettings(true)}><Settings /></button>
          <button className="icon" aria-label="新建子页面" title="新建子页面" onClick={() => setChild(true)}><Plus /></button>
          <button className="icon" aria-label="将页面移到回收站" title="将页面移到回收站" disabled={dirty} onClick={remove}><Trash2 /></button>
        </>}
      </div>
    </div>
    <div className="wiki-page-control">
      <div className="wiki-sync-state" data-status={sync?.error || sync?.connection === 'offline' ? 'error' : dirty ? 'pending' : 'ready'} role="status">
        <span className="wiki-sync-dot" /><span>{sync?.error || (sync?.connection === 'offline' ? '协作连接已断开，正在重连' :
          dirty ? '正在同步…' : sync?.connection === 'live' ? writable ? '已同步' : '只读' : '正在连接…')}</span>
        {!!sync?.viewers.length && <span className="wiki-online" title={sync.viewers.map(item => item.name).join('、')}>{sync.viewers.length} 位成员在线</span>}
      </div>
      <div className="wiki-tabs wiki-panel-tabs" role="group" aria-label="页面工具">
        {panels.map(([id,label,Icon]) => <button type="button" key={id} aria-pressed={pane === id} onClick={() => setPane(pane === id ? undefined : id)}>
          <Icon />{label}</button>)}
      </div>
    </div>
    <div className="wiki-page-layout" data-pane={!!pane}>
      <div className="wiki-canvas">
        <Suspense fallback={<p role="status" className="wiki-state">正在加载编辑器…</p>}>
          <KnowledgeEditor key={editorGeneration} ref={editor} page={page} editable={writable} accountId={accountId} onStatus={setSync}
            onRevoked={() => void reloadAccess(true)} onAttachment={image => chooseFile(true,image)} onReference={() => setReferences(true)}
            onLink={href => {
              const route = knowledgeRoute(href)
              if (!route) return false
              navigate(route)
              return true
            }} />
        </Suspense>
      </div>
      {pane && activePanel && <aside className="wiki-page-pane" aria-label={activePanel[1]}>
        <header><h2>{activePanel[1]}</h2><button className="icon" aria-label={'关闭' + activePanel[1]} onClick={() => setPane(undefined)}><X /></button></header>
        {pane === 'agent' && <PageAgent page={key} writable={writable} dirty={dirty} onRevoked={() => void reloadAccess(true)} />}
        {pane === 'discussion' && <PageComments page={key} writable={writable} accountId={accountId} />}
        {pane === 'history' && <PageVersions page={key} writable={writable} revision={revision} dirty={dirty} updated={result => {
          editor.current?.reset(result);setUpdated(result)
        }} />}
        {pane === 'attachments' && <PageAttachments page={key} writable={writable} files={files} busy={uploadBusy}
          upload={() => chooseFile(false)} copy={() => {addInline.current=false;setFilePicker(true)}} />}
        {pane === 'children' && <>
          {writable && <button className="chip wiki-icon-button" onClick={() => setChild(true)}><Plus />新建子页面</button>}
          <ChildPages page={key} navigate={navigate} />
        </>}
      </aside>}
    </div>
    <input ref={uploader} type="file" hidden aria-label="页面附件文件" onChange={event => {
      const file = event.target.files?.[0]
      event.target.value = ''
      if (!file) return
      if (imagesOnly && !/^image\/(png|jpeg|webp|gif|avif)$/.test(file.type)) return report(new Error('请选择可预览的图片文件'))
      void attach(() => uploadKnowledgeAttachment(key,file))
    }} />
    {filePicker && <FilePicker close={() => setFilePicker(false)} report={report}
      pick={file => void attach(() => knowledgeApi.copyAttachment({...key,sourcePath:file.path}))} />}
    {references && <KnowledgePicker title="引用 Wiki 页面或空间" close={() => setReferences(false)} pick={selected => editor.current?.insertLink(selected,selected.title)} />}
    {settings && <PageForm spaceId={space.id} existing={page} revision={revision} close={() => setSettings(false)} saved={result => {
      setUpdated(result);setSettings(false)
    }} />}
    {child && <PageForm spaceId={space.id} parent={{id:page.id,title:page.title}} close={() => setChild(false)} saved={child => navigate({spaceId:space.id,pageId:child.id})} />}
    {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
  </section>
}
