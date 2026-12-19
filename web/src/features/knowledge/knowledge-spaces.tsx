import { KnowledgeBreadcrumbs, DirectoryState, SpaceSearch, SearchResults, SpacePageList } from './knowledge-directory'
import { SpaceActionsMenu, SpaceActionDialog, useSpaceLinkCopy, type SpaceDialog } from './space-actions'
import { PageForm } from './page/page-form'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { knowledgeApi } from './knowledge-api'
import { useKnowledgeChatTarget } from './dock/knowledge-chat-context'
import { knowledgeDirectoryChanged } from './knowledge-data'
import type { WikiSyncStatus } from '../documents/editor/wiki-collaboration'
import { KnowledgePageView } from './page/knowledge-page'
import { knowledgeRoute, setPendingKnowledgeEdits, type KnowledgeRoute, type NavigateKnowledge } from './knowledge-route'
import { DocumentHeader } from '../documents/document-header'
import { useSpaceMetadata } from './page/knowledge-page-metadata'
import { DocumentWorkspace } from '../documents/document-workspace'
import { ChevronDownIcon, CloseIcon, StackIcon, UsersIcon } from '../../shared/ui/openai-icons'
import { usePanel } from '../../shared/ui/forms/panels'
import { pwaUpdateConfirmedUnload } from '../../app/pwa/pwa'
import { usePwaUpdateGuard } from '../../app/pwa/pwa-context'
import type { KnowledgeSpace } from '../../rpc/cloud/v1/knowledge_spaces_pb'
import { TooltipButton } from '../../shared/ui/tooltip'
import { WorkspaceCreateButton, WorkspacePageHeader, WorkspacePageSearch } from '../../shared/ui/workspace-page'
import './knowledge-spaces.css'

const MarkdownEditor = lazy(() => import('../documents/editor/markdown-editor'))
type SpaceView = 'overview' | 'contents' | 'trash'
const directoryViews = [{id:'overview',label:'概览'},{id:'contents',label:'内容'}] as const

function SpaceHome({space: loaded, navigate, refresh}: {space: KnowledgeSpace; navigate: NavigateKnowledge; refresh: () => void}) {
  const [view, setView] = useState<SpaceView>('overview')
  const [updated, setUpdated] = useState<KnowledgeSpace>()
  const [query, setQuery] = useState('')
  const [create, setCreate] = useState(false)
  const [dialog, setDialog] = useState<SpaceDialog>()
  const [menu, setMenu] = useState<HTMLButtonElement>()
  const [toolbar, setToolbar] = useState<HTMLDivElement | null>(null)
  const [sync, setSync] = useState<WikiSyncStatus>()
  const [writeRevoked, setWriteRevoked] = useState(false)
  const editorRoot = useRef<HTMLDivElement>(null)
  const {copy,copied} = useSpaceLinkCopy()
  const latest = updated && updated.metadataRevision > loaded.metadataRevision ? updated : loaded
  const owner = loaded.role === 'owner' && !writeRevoked
  const space = latest.role === loaded.role && !writeRevoked ? latest : {...latest, role:writeRevoked ? 'viewer' : loaded.role}
  const metadata = useSpaceMetadata(space, updateSpace)
  const canCreatePage = owner || space.role === 'editor'
  const shareLabel = owner ? '分享空间' : '空间成员'
  const selectedView = view === 'trash' && !canCreatePage ? 'overview' : view
  const dirty = !!(sync?.dirty || metadata.editor.dirty || metadata.editor.busy)
  useKnowledgeChatTarget(selectedView === 'trash' ? undefined : {spaceId:space.id, dirty, editorRoot})
  usePwaUpdateGuard({dirty, busy: metadata.editor.busy, autoBlocked: !!menu})

  useEffect(() => {
    setPendingKnowledgeEdits(dirty)
    if (!dirty) return
    const beforeUnload = (event: BeforeUnloadEvent) => {
      if (pwaUpdateConfirmedUnload()) return
      event.preventDefault()
      event.returnValue = ''
    }
    window.addEventListener('beforeunload',beforeUnload)
    return () => {
      setPendingKnowledgeEdits(false)
      window.removeEventListener('beforeunload',beforeUnload)
    }
  }, [dirty])

  function updateSpace(next: KnowledgeSpace) {
    setUpdated(previous => !previous || next.metadataRevision >= previous.metadataRevision ? next : previous)
  }

  function switchView(next: SpaceView) {
    if (next !== 'contents') setQuery('')
    setView(next)
  }

  const overviewVisible = selectedView === 'overview'
  const syncMessage = sync?.error || (sync?.conflict ? '空间正文有同步冲突' :
    sync?.connection === 'offline' ? '等待网络连接…' :
    metadata.editor.busy || sync?.dirty ? '正在保存…' : owner ? '已保存' : '只读')
  return <section className="knowledge-screen wiki-space-screen workspace-page" aria-label={space.name}>
    <DocumentWorkspace toolbar={overviewVisible ? setToolbar : undefined} title={
        <button type="button" className="wiki-title-menu" aria-label="空间导航" aria-haspopup="menu"
          aria-expanded={!!menu} onClick={event => setMenu(menu ? undefined : event.currentTarget)}>
          <StackIcon /><span>{space.name}</span><ChevronDownIcon />
        </button>
    } actions={<>
        {(overviewVisible && sync || metadata.editor.busy) && <span className="wiki-sync-state" role="status" title={syncMessage}
          data-status={sync?.error || sync?.conflict || sync?.connection === 'offline' ? 'error' : dirty ? 'pending' : 'ready'}>
          <span className="wiki-sync-dot" /><span className="wiki-sync-copy">{syncMessage}</span>
        </span>}
        <button type="button" className="chip wiki-share-button" aria-label={shareLabel} onClick={() => setDialog({space,action:'share'})}>
          <span className="wiki-member-avatar"><UsersIcon /></span><span className="wiki-share-label">{shareLabel}</span>
        </button>
        <TooltipButton type="button" className="icon" label="关闭空间" onClick={() => navigate({})}><CloseIcon /></TooltipButton>
    </>}>
    <KnowledgeBreadcrumbs current={space.name} navigate={navigate} />
    <WorkspacePageHeader
      heading={<DocumentHeader {...metadata} readOnly={!owner} titleLabel="空间名称" descriptionLabel="空间说明" showTags={false} />}
      actions={selectedView !== 'trash' ? <>
        <WorkspacePageSearch aria-label="搜索此空间" value={query} onChange={event => {
          const value = event.target.value
          setQuery(value)
          if (value.trim()) setView('contents')
        }} />
        {canCreatePage && <WorkspaceCreateButton aria-haspopup="dialog" onClick={() => setCreate(true)}>创建</WorkspaceCreateButton>}
      </> : undefined}
    />
    {copied && <p className="wiki-space-copy-feedback" role="status">访问地址已复制</p>}
    <div className="wiki-content-toolbar wiki-space-view-bar">
      <div className="wiki-tabs" role="group" aria-label="空间内容">
        {directoryViews.map(({id,label}) => <button type="button" key={id} aria-pressed={selectedView === id}
          onClick={() => switchView(id)}>{label}</button>)}
      </div>
    </div>
    <section className="wiki-space-overview" aria-label="空间概览" hidden={!overviewVisible}>
      <div ref={editorRoot} className="wiki-space-editor">
        {(sync?.error || sync?.connection === 'offline') && <p className="wiki-sync-alert" role="status">{syncMessage}</p>}
        <Suspense fallback={<p role="status" className="wiki-state">正在加载编辑器…</p>}>
          <MarkdownEditor space={space} editable={owner} toolbar={toolbar} onStatus={setSync} onSpaceChanged={updateSpace}
            onRevoked={() => {setWriteRevoked(true);refresh()}} onLink={href => {
              const route = knowledgeRoute(href)
              if (!route) return false
              navigate(route)
              return true
            }} />
        </Suspense>
      </div>
    </section>
    {selectedView === 'contents' && (query.trim() ?
      <SearchResults query={query} spaceIds={[space.id]} navigate={navigate} /> :
      <SpacePageList spaceId={space.id} trash={false} navigate={navigate} />)}
    {selectedView === 'trash' && <>
      <h2 className="wiki-space-trash-heading">空间回收站</h2>
      <SpacePageList spaceId={space.id} trash navigate={navigate} />
    </>}
    {menu && <SpaceActionsMenu anchor={menu} space={space} label="空间导航"
      close={() => setMenu(undefined)} select={action => setDialog({space,action})} copy={() => void copy(space)}
      viewTrash={() => switchView('trash')}
      views={directoryViews.map(({id,label}) => ({id,label,checked:selectedView === id,action:() => switchView(id)}))} />}
    {dialog && <SpaceActionDialog dialog={dialog} close={() => setDialog(undefined)} onRemove={() => navigate({})} />}
    {create && <PageForm spaceId={space.id} close={() => setCreate(false)} saved={page => {
      setCreate(false)
      navigate({spaceId:space.id,pageId:page.id})
    }} />}
    </DocumentWorkspace>
  </section>
}

function SpaceContents({spaceId, pageId, navigate, accountId}: {
  spaceId: string; pageId?: string; navigate: NavigateKnowledge; accountId: string
}) {
  const {data:space,busy,error,refresh} = usePanel(signal => knowledgeApi.getSpace({spaceId}, {signal}))
  useEffect(() => {
    const update = () => void refresh(true)
    window.addEventListener(knowledgeDirectoryChanged, update)
    if (!pageId) window.addEventListener('focus', update)
    return () => {
      window.removeEventListener(knowledgeDirectoryChanged, update)
      window.removeEventListener('focus', update)
    }
  }, [pageId,refresh])
  if (!space) return <section className="knowledge-screen workspace-page">
    <KnowledgeBreadcrumbs current="空间" navigate={navigate} />
    {error && <h1>无法打开资料空间</h1>}
    <DirectoryState state={{busy,error,refresh}} />
  </section>
  return pageId ? <KnowledgePageView key={pageId} space={space} pageId={pageId} navigate={navigate} accountId={accountId} />
    : <SpaceHome space={space} navigate={navigate} refresh={() => void refresh(true)} />
}

export function KnowledgeSpaceView({route, navigate, accountId}: {
  route: KnowledgeRoute; navigate: NavigateKnowledge; accountId: string
}) {
  return route.spaceId ? <SpaceContents key={route.spaceId} spaceId={route.spaceId} pageId={route.pageId}
    navigate={navigate} accountId={accountId} /> : <SpaceSearch navigate={navigate} />
}
