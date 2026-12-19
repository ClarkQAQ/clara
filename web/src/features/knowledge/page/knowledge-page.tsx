import { MembersDialog } from '../space-members'
import { PageForm } from './page-form'
import { usePageAttachments } from './use-page-attachments'
import { lazy, Suspense, useEffect, useEffectEvent, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { DocumentWorkspace } from '../../documents/document-workspace'
import { ConfirmAction, type ConfirmActionOptions } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { knowledgeApi } from '../knowledge-api'
import { useKnowledgeChatTarget } from '../dock/knowledge-chat-context'
import { knowledgeDirectoryChanged } from '../knowledge-data'
import type { MarkdownEditorHandle } from '../../documents/editor/markdown-editor'
import type { WikiSyncStatus } from '../../documents/editor/wiki-collaboration'
import { DocumentHeader } from '../../documents/document-header'
import { usePageMetadata } from './knowledge-page-metadata'
import { PageAttachments } from './knowledge-page-panels'
import { knowledgePath, knowledgeRoute, setPendingKnowledgeEdits, type NavigateKnowledge } from '../knowledge-route'
import { KnowledgeTopbar } from '../knowledge-topbar'
import {
  ChevronDownIcon, CloseIcon, DownloadIcon, FileIcon, LinkIcon, PaperclipIcon, SettingsSliderIcon,
  TrashIcon, UsersIcon,
} from '../../../shared/ui/openai-icons'
import { SidebarMenu, type SidebarMenuItem } from '../../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { usePanel } from '../../../shared/ui/forms/panels'
import { pwaUpdateConfirmedUnload } from '../../../app/pwa/pwa'
import { usePwaUpdateGuard } from '../../../app/pwa/pwa-context'
import type { KnowledgePage, KnowledgeSpace } from '../../../rpc/cloud/v1/knowledge_spaces_pb'
import { FilePicker } from '../../library/file-picker'

const MarkdownEditor = lazy(() => import('../../documents/editor/markdown-editor'))
export function KnowledgePageView({space,pageId,navigate,accountId}: {
  space: KnowledgeSpace; pageId: string; navigate: NavigateKnowledge; accountId: string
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
  const [copied,setCopied] = useState(false)
  const [members,setMembers] = useState(false)
  const [menu,setMenu] = useState<HTMLButtonElement>()
  const [toolbar,setToolbar] = useState<HTMLDivElement | null>(null)
  const canvas = useRef<HTMLDivElement>(null)
  const editor = useRef<MarkdownEditorHandle>(null)
  const accessRequest = useRef<AbortController>(null)
  const report = useErrorReporter()
  const [sync,setSync] = useState<WikiSyncStatus>()
  const page = updated ?? data
  const writable = role === 'owner' || role === 'editor'
  const revision = sync?.revision ?? page?.revision
  const metadata = usePageMetadata({page, writable:writable && !revoked, revision, update:applyMetadata, accessError:handleError})
  const dirty = !!sync?.dirty || (writable && (metadata.dirty || metadata.busy))
  const attachments = usePageAttachments({key, canvas, editor, editorGeneration, revoked, handleError, reloadAccess})
  useKnowledgeChatTarget(page && !revoked ? {spaceId: space.id, pageId, dirty, editorRoot: canvas} : undefined)
  usePwaUpdateGuard({dirty: dirty && !revoked, busy: attachments.busy || metadata.busy, autoBlocked: attachments.filePicker || !!menu})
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
      attachments.setAttachmentsOpen(open => !open)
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
    <div className="wiki-page-layout" data-pane={attachments.attachmentsOpen}>
      <div ref={canvas} className="wiki-canvas">
        <Suspense fallback={<p role="status" className="wiki-state">正在加载编辑器…</p>}>
          <MarkdownEditor key={editorGeneration} ref={editor} toolbar={toolbar} page={page} editable={writable} accountId={accountId} onStatus={setSync}
            onRevoked={() => void reloadAccess(true)} onAttachment={image => attachments.chooseFile(true,image)}
            onLink={href => {
              const route = knowledgeRoute(href)
              if (!route) return false
              navigate(route)
              return true
            }} />
        </Suspense>
      </div>
      {attachments.attachmentsOpen && <aside className="wiki-page-pane" aria-label="附件">
        <header><h2>附件</h2><TooltipButton className="icon" label="关闭附件" onClick={() => attachments.setAttachmentsOpen(false)}><CloseIcon /></TooltipButton></header>
        <PageAttachments page={key} writable={writable} files={attachments.files} busy={attachments.busy}
          upload={() => attachments.chooseFile(false)} copy={() => attachments.setFilePicker(true)} />
      </aside>}
    </div>
    <input ref={attachments.uploader} type="file" hidden aria-label="页面附件文件" onChange={event => {
      const file = event.target.files?.[0]
      event.target.value = ''
      if (file) attachments.uploadAttachment(file)
    }} />
    {attachments.filePicker && <FilePicker close={() => attachments.setFilePicker(false)} pick={files => void attachments.copyAttachments(files.map(file => file.path))} />}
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
