import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useRef, useState } from 'react'
import { StorageShareDialog } from '@clara/sharing/web/storage-members'
import { downloadResource, libraryRequest } from '../../../../web/src/shared/api/transfers'
import { checkHttpResponse } from '../../../../web/src/shared/errors/errors'
import { notifyLibraryChanged } from '@clara/storage/web/library-nodes'
import { DocumentWorkspace } from '@clara/documents/web/document-workspace'
import { ConfirmAction, type ConfirmActionOptions } from '../../../../web/src/shared/ui/dialog'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { useKnowledgeChatTarget } from '../dock/knowledge-chat-context'
import { knowledgePath, knowledgeRoute, setPendingKnowledgeEdits, type NavigateKnowledge } from '../knowledge-route'
import { ChevronDownIcon, CloseIcon, DownloadIcon, FileIcon, LinkIcon, TrashIcon, UsersIcon } from '../../../../web/src/shared/ui/openai-icons'
import { SidebarMenu, type SidebarMenuItem } from '../../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { pwaUpdateConfirmedUnload } from '../../../../web/src/app/pwa/pwa'
import { usePwaUpdateGuard } from '../../../../web/src/app/pwa/pwa-context'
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
      title:t('knowledge.trashPage'),description:t('knowledge.confirmTrash', { title: page.title }),label:t('knowledge.trash'),danger:true,
      run:async () => {
        checkHttpResponse(await libraryRequest('entry',{id:pageId},{method:'DELETE'}))
        notifyLibraryChanged()
        navigate({})
      },
    })
  }

  const menuItems: SidebarMenuItem[] = [
    {id:'link',label:copied ? t('knowledge.copied') : t('knowledge.copyLink'),icon:<LinkIcon />,action:() => {
      void navigator.clipboard.writeText(new URL(knowledgePath({pageId}), location.origin).href).then(() => setCopied(true),report)
      setMenu(undefined)
    }},
    {id:'download',label:t('knowledge.download'),icon:<DownloadIcon />,disabled:dirty,action:() => {
      setMenu(undefined)
      if (page) void downloadResource({kind:'library',entryId:pageId,name:page.title + '.md'}).catch(report)
    }},
  ]
  if (page?.role === 'owner') {
    menuItems.unshift({id:'share',label:t('knowledge.sharePage'),icon:<UsersIcon />,action:() => {setMenu(undefined);setMembers(true)}})
    menuItems.push({id:'delete',label:t('knowledge.trashPage'),icon:<TrashIcon />,separated:true,danger:true,disabled:dirty,
      action:() => {setMenu(undefined);remove()}})
  }
  const title = <button type="button" className="wiki-title-menu" aria-label={t('knowledge.menu')} aria-haspopup="menu" aria-expanded={!!menu}
    disabled={!page} onClick={event => setMenu(menu ? undefined : event.currentTarget)}>
    <FileIcon /><span>{page?.title || t('knowledge.page')}</span><ChevronDownIcon />
  </button>
  const actions = <>
    {status}
    {page?.role === 'owner' && <button type="button" className="wiki-share-button" onClick={() => setMembers(true)} aria-label={t('knowledge.sharePage')}>
      <span className="wiki-member-avatar" aria-hidden="true">{page.title.slice(0,1)}</span><span className="wiki-share-label">{t('knowledge.share')}</span>
    </button>}
    <TooltipButton type="button" className="icon" label={t('knowledge.closePage')} onClick={() => navigate({})}><CloseIcon /></TooltipButton>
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
        {menu && <SidebarMenu anchor={menu} close={() => setMenu(undefined)} label={t('knowledge.menu')} items={menuItems} />}
      </section>
    </DocumentWorkspace>
  </div>
}
