import { lazy, Suspense, useEffect, useEffectEvent, useId, useLayoutEffect, useRef, useState, type FormEvent, type RefObject } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { DocumentWorkspace } from './document-workspace'
import { DisplayError, errorMessage, errorReason } from './errors'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from './dialog'
import { useErrorReporter } from './error-provider'
import { RoundedTextarea } from './form-controls'
import { imageUploadAccept, prepareImageUpload } from './image-upload'
import { knowledgeApi, uploadKnowledgeAttachment, type PageKey } from './knowledge-api'
import { useKnowledgeChatTarget } from './knowledge-chat-context'
import { knowledgeDirectoryChanged } from './knowledge-data'
import type { MarkdownEditorHandle, WikiSyncStatus } from './markdown-editor'
import { DocumentHeader, WikiTagInput } from './document-header'
import { wikiTagsWithInput } from './document-metadata'
import { usePageMetadata, validateWikiTags } from './knowledge-page-metadata'
import { PageAttachments } from './knowledge-page-panels'
import { knowledgePath, knowledgeRoute, setPendingKnowledgeEdits, type KnowledgeRoute } from './knowledge-route'
import { MembersDialog } from './knowledge-spaces'
import { KnowledgeTopbar } from './knowledge-topbar'
import {
  ChevronDownIcon, CloseIcon, DownloadIcon, FileIcon,
  LinkIcon, PaperclipIcon, SettingsSliderIcon, TrashIcon, UsersIcon,
} from './openai-icons'
import { SidebarMenu, type SidebarMenuItem } from './sidebar-menu'
import { TooltipButton } from './tooltip'
import { usePanel } from './panels'
import { pwaUpdateConfirmedUnload, usePwaUpdateGuard } from './pwa'
import type { KnowledgeAttachment, KnowledgePage, KnowledgeSpace } from './rpc/cloud/v1/knowledge_spaces_pb'
import { useStartUpload, useUploadBusy } from './upload-tasks'
import { FilePicker } from './workspace'

const MarkdownEditor = lazy(() => import('./markdown-editor'))
type Navigate = (route: KnowledgeRoute) => void

export function PageForm({spaceId,existing,revision,close,saved}: {
  spaceId: string; existing?: KnowledgePage; revision?:bigint;
  close: () => void; saved: (page: KnowledgePage) => void
}) {
  const report = useErrorReporter()
  const [title,setTitle] = useState(existing?.title ?? '')
  const [description,setDescription] = useState(existing?.description ?? '')
  const [tags,setTags] = useState(existing?.tags ?? [])
  const [metadataRevision] = useState(existing?.metadataRevision)
  const [tagText,setTagText] = useState('')
  const [tagError,setTagError] = useState('')
  const [busy,setBusy] = useState(false)
  const tagId = useId()
  const tagInput = useRef<HTMLInputElement>(null)
  const composingTag = useRef(false)

  function collectTags() {
    const values = wikiTagsWithInput(tags, tagText)
    const error = validateWikiTags(values)
    setTagError(error)
    if (error) return undefined
    setTags(values)
    setTagText('')
    return values
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!title.trim() || busy || composingTag.current) return
    const pageTags = collectTags()
    if (!pageTags) {
      tagInput.current?.focus()
      return
    }
    setBusy(true)
    try {
      const meta = {spaceId,title:title.trim(),description:description.trim(),tags:pageTags}
      const page = existing ? await knowledgeApi.updatePage({...meta,pageId:existing.id,baseRevision:revision,baseMetadataRevision:metadataRevision}) : await knowledgeApi.createPage(meta)
      saved(page)
    } catch (reason) {report(reason)} finally {setBusy(false)}
  }

  return <Dialog title={existing ? '页面设置' : '新建页面'} close={close} closeDisabled={busy}>
    <form className="work-form" onSubmit={event => void submit(event)}>
      <label>页面名称<input value={title} required autoFocus maxLength={160} disabled={busy} onChange={event => setTitle(event.target.value)} /></label>
      <label>页面摘要<RoundedTextarea value={description} rows={3} maxLength={1000} disabled={busy} onChange={event => setDescription(event.target.value)} /></label>
      <div className="wiki-tag-field">
        <label htmlFor={tagId}>标签</label>
        <WikiTagInput id={tagId} ref={tagInput} value={tagText} tags={tags} disabled={busy} placeholder="输入标签后按回车"
          aria-invalid={!!tagError} aria-describedby={tagError ? `${tagId}-error` : undefined}
          removeTag={tag => {
            tagInput.current?.focus()
            setTags(previous => previous.filter(value => value !== tag))
            setTagError('')
          }} onChange={event => {
            setTagText(event.target.value)
            setTagError('')
          }} onCompositionStart={() => {composingTag.current = true}}
          onCompositionEnd={() => {composingTag.current = false}} onKeyDown={event => {
            if (event.key !== 'Enter' || composingTag.current || event.nativeEvent.isComposing || event.keyCode === 229) return
            event.preventDefault()
            collectTags()
          }} />
        {tagError && <p id={`${tagId}-error`} className="wiki-metadata-error" role="alert">{tagError}</p>}
      </div>
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy || !title.trim()}>{busy ? '正在保存…' : existing ? '保存设置' : '创建页面'}</button>
      </div>
    </form>
  </Dialog>
}

const attachmentUploaded = 'clara:knowledge-attachment-uploaded'
type UploadedAttachment = {
  page: PageKey
  file: KnowledgeAttachment
  insertAt?: {canvas: RefObject<HTMLDivElement | null>; generation: number}
}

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
  const [confirm,setConfirm] = useState<ConfirmActionOptions>()
  const [attachmentsOpen,setAttachmentsOpen] = useState(false)
  const [files,setFiles] = useState<KnowledgeAttachment[]>([])
  const [filePicker,setFilePicker] = useState(false)
  const [copyBusy,setCopyBusy] = useState(false)
  const [copied,setCopied] = useState(false)
  const [members,setMembers] = useState(false)
  const [menu,setMenu] = useState<HTMLButtonElement>()
  const [toolbar,setToolbar] = useState<HTMLDivElement | null>(null)
  const uploader = useRef<HTMLInputElement>(null)
  const canvas = useRef<HTMLDivElement>(null)
  const editor = useRef<MarkdownEditorHandle>(null)
  const accessRequest = useRef<AbortController>(null)
  const copyPending = useRef(false)
  const uploadChoice = useRef({inline:false, image:false})
  const uploadKey = `wiki:${space.id}:${pageId}`
  const startUpload = useStartUpload()
  const uploadBusy = useUploadBusy(uploadKey)
  const report = useErrorReporter()
  const [sync,setSync] = useState<WikiSyncStatus>()
  const page = updated ?? data
  const writable = role === 'owner' || role === 'editor'
  const revision = sync?.revision ?? page?.revision
  const metadata = usePageMetadata({page, writable:writable && !revoked, revision, update:applyMetadata, accessError:handleError})
  const dirty = !!sync?.dirty || (writable && (metadata.dirty || metadata.busy))
  useKnowledgeChatTarget(page && !revoked ? {spaceId: space.id, pageId, dirty, editorRoot: canvas} : undefined)
  usePwaUpdateGuard({dirty: dirty && !revoked, busy: copyBusy || uploadBusy || metadata.busy, autoBlocked: filePicker || !!menu})
  const connected = sync?.connection === 'live'
  const checkRole = useEffectEvent(() => { if (role !== 'owner') void reloadAccess(false) })
  const refreshMetadata = useEffectEvent(async (signal: AbortSignal) => {
    try {
      const latest = await knowledgeApi.getPage(key, {signal})
      if (signal.aborted) return
      applyMetadata(latest)
    } catch (reason) {
      if (!signal.aborted) handleError(reason)
    }
  })
  const loadAttachments = useEffectEvent(async (signal: AbortSignal) => {
    const known = new Set(files.map(file => file.id))
    try {
      const {attachments} = await knowledgeApi.listAttachments(key,{signal})
      if (signal.aborted) return
      const listed = new Set(attachments.map(file => file.id))
      setFiles(previous => [...attachments,...previous.filter(file => !known.has(file.id) && !listed.has(file.id))])
    } catch (reason) {
      if (!signal.aborted) handleError(reason)
    }
  })

  useEffect(() => {
    let controller: AbortController | undefined
    const refresh = () => {
      controller?.abort()
      controller = new AbortController()
      void refreshMetadata(controller.signal)
    }
    window.addEventListener(knowledgeDirectoryChanged, refresh)
    return () => {
      window.removeEventListener(knowledgeDirectoryChanged, refresh)
      controller?.abort()
    }
  }, [space.id, pageId])

  useEffect(() => () => accessRequest.current?.abort(),[])
  useEffect(() => {
    if (connected && !revoked) checkRole()
  }, [connected,revoked])

  useEffect(() => {
    setPendingKnowledgeEdits(dirty && !revoked)
    return () => setPendingKnowledgeEdits(false)
  }, [dirty,revoked])

  useEffect(() => {
    if (!attachmentsOpen || revoked) return
    const controller = new AbortController()
    void loadAttachments(controller.signal)
    return () => controller.abort()
  }, [attachmentsOpen, revoked, space.id, pageId])

  useLayoutEffect(() => {
    if (revoked) return
    const uploaded = (event: Event) => {
      const {page, file, insertAt} = (event as CustomEvent<UploadedAttachment>).detail
      if (page.spaceId !== space.id || page.pageId !== pageId) return
      addAttachment(file)
      if (insertAt && insertAt.canvas === canvas && insertAt.generation === editorGeneration) {
        try {editor.current?.insertAttachment(file)} catch (reason) {report(reason)}
      }
    }
    window.addEventListener(attachmentUploaded, uploaded)
    return () => window.removeEventListener(attachmentUploaded, uploaded)
  }, [space.id, pageId, revoked, editorGeneration, report])

  useEffect(() => {
    if (!dirty || revoked) return
    const beforeUnload = (event: BeforeUnloadEvent) => {
      if (pwaUpdateConfirmedUnload()) return
      event.preventDefault()
      event.returnValue = ''
    }
    window.addEventListener('beforeunload',beforeUnload)
    return () => window.removeEventListener('beforeunload',beforeUnload)
  }, [dirty,revoked])

  function applyMetadata(latest: KnowledgePage) {
    setUpdated(previous => {
      const snapshot = previous ?? data
      if (!snapshot) return latest
      if (latest.metadataRevision <= snapshot.metadataRevision) return snapshot
      const {title, description, tags, updatedAt, metadataRevision} = latest
      return {...snapshot, title, description, tags, updatedAt, metadataRevision}
    })
  }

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
    if (copyPending.current || uploadBusy || !uploader.current) return
    uploadChoice.current = {inline, image}
    uploader.current.accept = image ? imageUploadAccept : ''
    uploader.current.click()
  }

  function addAttachment(file: KnowledgeAttachment) {
    setFiles(previous => [...previous.filter(item => item.id !== file.id),file])
  }

  function uploadAttachment(file: File) {
    if (copyPending.current || uploadBusy) return
    const {inline, image} = uploadChoice.current
    const insertAt = inline ? {canvas, generation: editorGeneration} : undefined
    let prepared: File | undefined
    startUpload({file, key: uploadKey,
      run: async ({file, signal, onProgress, id}) => {
        prepared ??= await prepareImageUpload(file, 'wiki', signal, image)
        signal.throwIfAborted()
        return uploadKnowledgeAttachment(key, prepared, {signal, onProgress, idempotencyKey:id})
      },
      onSuccess: uploaded => {
        window.dispatchEvent(new CustomEvent<UploadedAttachment>(attachmentUploaded, {detail:{page:key, file:uploaded, insertAt}}))
      },
      onError: reason => {
        if (uploader.current && ['operation_forbidden', 'resource_not_found', 'login_required'].includes(errorReason(reason))) void reloadAccess(true)
      },
    })
  }

  async function copyAttachments(paths: string[]) {
    if (copyPending.current || uploadBusy) return
    copyPending.current = true
    setCopyBusy(true)
    try {
      const failed: string[] = []
      let refreshAccess = false
      for (const sourcePath of paths) {
        try {
          addAttachment(await knowledgeApi.copyAttachment({...key,sourcePath}))
        } catch (reason) {
          const message = errorMessage(reason)
          failed.push(message ? `${sourcePath}（${message}）` : sourcePath)
          const code = ConnectError.from(reason).code
          refreshAccess ||= code === Code.PermissionDenied || code === Code.Unauthenticated
        }
      }
      if (failed.length) report(new DisplayError(`无法复制 ${failed.join('、')}`))
      if (refreshAccess) void reloadAccess(true)
    } catch (reason) {
      handleError(reason)
    } finally {
      copyPending.current = false
      setCopyBusy(false)
    }
  }

  async function downloadMarkdown() {
    if (!page) return
    const markdown = await (editor.current?.markdown() ?? page.markdown)
    const blob = new Blob([markdown],{type:'text/markdown;charset=utf-8'})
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
      title:'将页面移到回收站',description:`将「${page.title}」移到此空间的回收站？`,label:'移到回收站',danger:true,
      run:async () => {
        await knowledgeApi.deletePage(key)
        navigate({spaceId:space.id})
      },
    })
  }

  const closePage = <TooltipButton type="button" className="icon" label="关闭页面" onClick={() => navigate({spaceId:space.id})}><CloseIcon /></TooltipButton>
  if (!page || revoked) return <section className="knowledge-screen wiki-page-screen workspace-page">
    <KnowledgeTopbar><div className="wiki-topbar-actions">{closePage}</div></KnowledgeTopbar>
    {(busy && !revoked) || reloading ? <p role="status" className="subtle">正在读取页面…</p> : <>
      <h1>无法访问此页面</h1>
      <p className="wiki-page-state">{revoked ? '页面已移除，或你的访问权限已变更。' : error}</p>
      <button className="chip" onClick={() => void reloadAccess(true)}>重新读取</button>
    </>}
  </section>

  const shareLabel = role === 'owner' ? '分享所属空间' : '空间成员'
  const menuItems: SidebarMenuItem[] = [
    {id:'share',label:shareLabel,icon:<UsersIcon />,action:() => {setMenu(undefined);setMembers(true)}},
    {id:'link',label:copied ? '访问地址已复制' : '复制访问地址',icon:<LinkIcon />,action:() => {
      void navigator.clipboard.writeText(new URL(knowledgePath({spaceId:space.id,pageId}), location.origin).href).then(() => setCopied(true),report)
      setMenu(undefined)
    }},
    {id:'download',label:'下载 Markdown',icon:<DownloadIcon />,action:() => {setMenu(undefined);void downloadMarkdown().catch(report)}},
    {id:'attachments',label:'附件',icon:<PaperclipIcon />,action:() => {
      setMenu(undefined)
      setAttachmentsOpen(open => !open)
    }},
  ]
  if (writable) menuItems.push(
    {id:'settings',label:'页面设置',icon:<SettingsSliderIcon />,separated:true,disabled:dirty || !!metadata.draft,action:() => {setMenu(undefined);setSettings(true)}},
    {id:'delete',label:'将页面移到回收站',icon:<TrashIcon />,separated:true,danger:true,disabled:dirty,action:() => {setMenu(undefined);remove()}},
  )
  const syncMessage = sync?.error || (sync?.connection === 'offline' ? '协作连接已断开，正在重连' :
    sync?.source?.conflict ? '原文有同步冲突' : sync?.draft !== undefined ? '有待处理的本地草稿' :
    metadata.busy ? '正在保存页面属性…' : sync?.dirty ? '正在同步…' :
    sync?.connection === 'live' ? writable ? '已同步' : '只读' : '正在连接…')
  const titleMenu = (
      <button type="button" className="wiki-title-menu" aria-label="页面菜单" aria-haspopup="menu" aria-expanded={!!menu}
        onClick={event => setMenu(menu ? undefined : event.currentTarget)}>
        <FileIcon /><span>{page.title}</span><ChevronDownIcon />
      </button>
  )
  const actions = <>
      <span className="wiki-sync-state" data-status={sync?.error || sync?.source?.conflict || sync?.connection === 'offline' ? 'error' : sync?.dirty || metadata.busy ? 'pending' : 'ready'}
        role="status" title={syncMessage}>
        <span className="wiki-sync-dot" /><span className="wiki-sync-copy">{syncMessage}</span>
      </span>
      <button type="button" className="wiki-share-button" onClick={() => setMembers(true)} aria-label={shareLabel}>
        <span className="wiki-member-avatar" aria-hidden="true">{space.name.slice(0,1)}</span><span className="wiki-share-label">{role === 'owner' ? '分享' : '空间成员'}</span>
      </button>
      {closePage}
  </>
  const pageContent = <section className="knowledge-screen wiki-page-screen workspace-page" aria-label={page.title}>
    <DocumentHeader value={page} editor={metadata} readOnly={!writable} titleLabel="页面标题"
      descriptionLabel="页面描述" tagLabel="新标签" />
    {(sync?.error || sync?.connection === 'offline') && <p className="wiki-sync-alert" role="status">{syncMessage}</p>}
    <div className="wiki-page-layout" data-pane={attachmentsOpen}>
      <div ref={canvas} className="wiki-canvas">
        <Suspense fallback={<p role="status" className="wiki-state">正在加载编辑器…</p>}>
          <MarkdownEditor key={editorGeneration} ref={editor} toolbar={toolbar} page={page} editable={writable} accountId={accountId} onStatus={setSync}
            onRevoked={() => void reloadAccess(true)} onAttachment={image => chooseFile(true,image)}
            onLink={href => {
              const route = knowledgeRoute(href)
              if (!route) return false
              navigate(route)
              return true
            }} />
        </Suspense>
      </div>
      {attachmentsOpen && <aside className="wiki-page-pane" aria-label="附件">
        <header><h2>附件</h2><TooltipButton className="icon" label="关闭附件" onClick={() => setAttachmentsOpen(false)}><CloseIcon /></TooltipButton></header>
        <PageAttachments page={key} writable={writable} files={files} busy={copyBusy || uploadBusy}
          upload={() => chooseFile(false)} copy={() => setFilePicker(true)} />
      </aside>}
    </div>
    <input ref={uploader} type="file" hidden aria-label="页面附件文件" onChange={event => {
      const file = event.target.files?.[0]
      event.target.value = ''
      if (file) uploadAttachment(file)
    }} />
    {filePicker && <FilePicker close={() => setFilePicker(false)} pick={files => void copyAttachments(files.map(file => file.path))} />}
    {settings && <PageForm spaceId={space.id} existing={page} revision={revision} close={() => setSettings(false)} saved={result => {
      applyMetadata(result);setSettings(false)
    }} />}
    {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
    {members && <MembersDialog space={{...space,role}} close={() => setMembers(false)} />}
    {menu && <SidebarMenu anchor={menu} close={() => setMenu(undefined)} label="页面菜单" items={menuItems} />}
  </section>
  return <div className="wiki-page-workspace">
    <DocumentWorkspace title={titleMenu} toolbar={setToolbar} actions={actions}>{pageContent}</DocumentWorkspace>
  </div>
}
