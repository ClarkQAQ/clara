import { useEffect, useRef, useState } from 'react'
import { StorageShareDialog } from '../../sharing/storage-members'
import { downloadResource, libraryRequest } from '../../../shared/api/transfers'
import { checkHttpResponse } from '../../../shared/errors/errors'
import { notifyLibraryChanged } from '../../library/library-nodes'
import { DocumentWorkspace } from '../../documents/document-workspace'
import { ConfirmAction, type ConfirmActionOptions } from '../../../shared/ui/dialog'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { useKnowledgeChatTarget } from '../dock/knowledge-chat-context'
import { knowledgePath, knowledgeRoute, setPendingKnowledgeEdits, type NavigateKnowledge } from '../knowledge-route'
import { ChevronDownIcon, CloseIcon, DownloadIcon, FileIcon, LinkIcon, TrashIcon, UsersIcon } from '../../../shared/ui/openai-icons'
import { SidebarMenu, type SidebarMenuItem } from '../../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { pwaUpdateConfirmedUnload } from '../../../app/pwa/pwa'
import { usePwaUpdateGuard } from '../../../app/pwa/pwa-context'
import { OKFDocument, useOKFDocument } from './okf-document'

export function KnowledgePageView({pageId,navigate,accountId}: {
  pageId: string; navigate: NavigateKnowledge; accountId: string
}) {
  const document = useOKFDocument(pageId)
  const {page, dirty, status} = document
  const [confirm,setConfirm] = useState<ConfirmActionOptions>()
  const [copied,setCopied] = useState(false)
  const [members,setMembers] = useState(false)
  const [menu,setMenu] = useState<HTMLButtonElement>()
  const [toolbar,setToolbar] = useState<HTMLDivElement | null>(null)
  const canvas = useRef<HTMLDivElement>(null)
  const report = useErrorReporter()
  useKnowledgeChatTarget(page ? {pageId, dirty, editorRoot: canvas} : undefined)
  usePwaUpdateGuard({autoBlocked: !!menu})

  useEffect(() => {
    setPendingKnowledgeEdits(dirty)
    const beforeUnload = (event: BeforeUnloadEvent) => {
      if (pwaUpdateConfirmedUnload()) return
      event.preventDefault()
      event.returnValue = ''
    }
    if (dirty) window.addEventListener('beforeunload',beforeUnload)
    return () => {
      setPendingKnowledgeEdits(false)
      window.removeEventListener('beforeunload',beforeUnload)
    }
  }, [dirty])

  function remove() {
    if (!page) return
    setConfirm({
      title:'将页面移到回收站',description:'将「' + page.title + '」移到回收站？',label:'移到回收站',danger:true,
      run:async () => {
        checkHttpResponse(await libraryRequest('entry',{id:pageId},{method:'DELETE'}))
        notifyLibraryChanged()
        navigate({})
      },
    })
  }

  const menuItems: SidebarMenuItem[] = [
    {id:'link',label:copied ? '访问地址已复制' : '复制访问地址',icon:<LinkIcon />,action:() => {
      void navigator.clipboard.writeText(new URL(knowledgePath({pageId}), location.origin).href).then(() => setCopied(true),report)
      setMenu(undefined)
    }},
    {id:'download',label:'下载 Markdown',icon:<DownloadIcon />,disabled:dirty,action:() => {
      setMenu(undefined)
      if (page) void downloadResource({kind:'library',entryId:pageId,name:page.title + '.md'}).catch(report)
    }},
  ]
  if (page?.role === 'owner') {
    menuItems.unshift({id:'share',label:'分享页面',icon:<UsersIcon />,action:() => {setMenu(undefined);setMembers(true)}})
    menuItems.push({id:'delete',label:'将页面移到回收站',icon:<TrashIcon />,separated:true,danger:true,disabled:dirty,
      action:() => {setMenu(undefined);remove()}})
  }
  const title = <button type="button" className="wiki-title-menu" aria-label="页面菜单" aria-haspopup="menu" aria-expanded={!!menu}
    disabled={!page} onClick={event => setMenu(menu ? undefined : event.currentTarget)}>
    <FileIcon /><span>{page?.title || '页面'}</span><ChevronDownIcon />
  </button>
  const actions = <>
    {status}
    {page?.role === 'owner' && <button type="button" className="wiki-share-button" onClick={() => setMembers(true)} aria-label="分享页面">
      <span className="wiki-member-avatar" aria-hidden="true">{page.title.slice(0,1)}</span><span className="wiki-share-label">分享</span>
    </button>}
    <TooltipButton type="button" className="icon" label="关闭页面" onClick={() => navigate({})}><CloseIcon /></TooltipButton>
  </>
  return <div className="wiki-page-workspace">
    <DocumentWorkspace title={title} toolbar={setToolbar} actions={actions}>
      <section className="knowledge-screen wiki-page-screen workspace-page" aria-label={page?.title}>
        <OKFDocument document={document} canvas={canvas} toolbar={toolbar} accountId={accountId} onLink={href => {
          const route = knowledgeRoute(href)
          if (!route) return false
          navigate(route)
          return true
        }} />
        {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
        {members && page && <StorageShareDialog target={{entryId:pageId, kind:'page', name:page.title}} close={() => setMembers(false)} />}
        {menu && <SidebarMenu anchor={menu} close={() => setMenu(undefined)} label="页面菜单" items={menuItems} />}
      </section>
    </DocumentWorkspace>
  </div>
}
