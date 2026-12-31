import { t } from '../../../web/src/shared/i18n'
import { exportArchive, extractArchive } from './uploads/archives'
import { PageForm } from '@clara/knowledge/web/page/page-form'
import { LibraryDestination, type Relocation } from './browser/library-destination'
import { LibraryResults } from './browser/library-results'
import { LibraryToolbar } from './browser/library-toolbar'
import { useLibraryNavigation } from './browser/use-library-navigation'
import { useLibraryUpload } from './browser/use-library-upload'
import { useEffect, useRef, useState } from 'react'
import { ArchiveArrowUp, ArrowUpRight, Copy, Download, FolderInput, Pencil, Share2, Star, Trash2, Unlink2, Upload } from 'lucide-react'
import { libraryRequest } from '../../../web/src/shared/api/transfers'
import { checkHttpResponse } from '../../../web/src/shared/errors/errors'
import { useComposerLibrary, type ComposerLibrarySelection } from '@clara/chat/web/composer/attachments/composer-library'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { ConfirmAction, Dialog } from '../../../web/src/shared/ui/dialog'
import type { LibraryCategory } from './browser/library-filters'
import { LibraryShareDialog, RemoveLibraryShareDialog, libraryShareLabel } from './library-share'
import { CreateMemoryDialog } from './assets/memory-editor'
import { SidebarMenu, type SidebarMenuItem } from '../../../web/src/shared/ui/sidebar-menu'
import { libraryJSON, libraryNodeTitle, mutation, nodeLabels, type LibraryNode } from './library-nodes'
import type { KnowledgeRoute } from '@clara/knowledge/web/knowledge-route'

type ManagedNode = LibraryNode & { canCopy?: boolean; canMove?: boolean; canRename?: boolean; canDelete?: boolean; canExtract?: boolean }

export function LibraryBrowser({
  navigate,
  trash,
  openShared,
  accountId,
  initialCategory,
  initialFolder = '',
  startChat,
}: {
  navigate: (route: KnowledgeRoute) => void
  trash: () => void
  openShared: () => void
  accountId?: string
  initialCategory?: LibraryCategory
  initialFolder?: string
  startChat: (selection: ComposerLibrarySelection) => void
}) {
  const report = useErrorReporter()
  const navigation = useLibraryNavigation({ accountId, initialCategory, initialFolder, navigate })
  const { parent, open, entries } = navigation
  const { writable, uploadFiles, dragging, dropHandlers } = useLibraryUpload(parent, navigation.restoringFolder)
  const { key, selection, refresh, selecting, clearSelection, selectedNodes, revision } = entries
  const chat = useComposerLibrary(startChat, key)
  const [rowMenu, setRowMenu] = useState<{ node: ManagedNode; anchor: HTMLButtonElement; preferAbove: boolean }>()
  const [rename, setRename] = useState<LibraryNode>()
  const [relocate, setRelocate] = useState<Relocation>()
  const [removing, setRemoving] = useState<LibraryNode>()
  const [leavingShare, setLeavingShare] = useState<LibraryNode>()
  const menuRequest = useRef<AbortController | undefined>(undefined)
  const [create, setCreate] = useState('')
  const [sharing, setSharing] = useState<LibraryNode>()
  const [busy, setBusy] = useState(false)

  useEffect(() => () => menuRequest.current?.abort(), [initialFolder, initialCategory, accountId])
  function showActions(node: LibraryNode, anchor: HTMLButtonElement) {
    if (rowMenu?.anchor === anchor) {
      setRowMenu(undefined)
      return
    }
    menuRequest.current?.abort()
    const controller = new AbortController()
    menuRequest.current = controller
    setRowMenu({ node, anchor, preferAbove: anchor.getBoundingClientRect().top > window.innerHeight / 2 })
    void libraryJSON<ManagedNode>('entry', { id: node.id, actions: '1' }, { signal: controller.signal })
      .then((item) => {
        if (!controller.signal.aborted) setRowMenu((current) => current?.anchor === anchor ? { ...current, node: item } : current)
      })
      .catch((err) => {
        if (!controller.signal.aborted) report(err)
      })
  }

  async function submit(form: HTMLFormElement) {
    const data = new FormData(form)
    const name = String(data.get('name') || '').trim()
    if (!name || busy) return
    setBusy(true)
    try {
      if (rename) await libraryJSON('entry', { id: rename.id }, mutation('PATCH', { name }))
      else {
        const result = await libraryJSON<LibraryNode>('entry', {}, mutation('POST', { kind: create, name, parentId: parent?.id || 'root' }))
        if (create === 'skill') open(result)
      }
      setCreate('')
      setRename(undefined)
      refresh()
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }

  function rowActions(node: ManagedNode, anchor: HTMLButtonElement): SidebarMenuItem[] {
    const action = (run: () => void) => () => {
      setRowMenu(undefined)
      run()
    }
    const grid = navigation.layout === 'grid'
    const items: SidebarMenuItem[] = [{ id: 'open', label: t('common.open'), icon: grid && <ArrowUpRight />, action: action(() => open(node)) }]
    if (grid) {
      items.push({id: 'favorite', label: node.favorite ? t('library.unfavorite') : t('library.favorites'), icon: <Star />, action: action(() => entries.toggleFavorite(node))})
    }
    if (node.canRename) {
      items.push({ id: 'rename', label: t('common.rename'), icon: grid && <Pencil />, action: action(() => setRename(node)) })
    }
    if (node.canCopy) items.push({ id: 'copy', label: t('common.copy'), icon: <Copy />, action: action(() => setRelocate({ mode: 'copy', node })) })
    if (node.canMove) items.push({ id: 'move', label: t('library.moveTo'), icon: <FolderInput />, action: action(() => setRelocate({ mode: 'move', node })) })
    if (node.canExtract) {
      items.push({ id: 'extract', label: t('library.extract'), icon: <ArchiveArrowUp />, action: action(() => void extractArchive(node.id).catch(report)) })
    }
    items.push({ id: 'export', label: t('library.export'), icon: <Download />, action: action(() => void exportArchive([node]).catch(report)) })
    const shareLabel = libraryShareLabel(node)
    if (shareLabel) {
      const share = {id: 'share', label: shareLabel, icon: <Share2 />, action: action(() => setSharing(node))}
      if (grid) items.unshift(share)
      else items.push(share)
    }
    if (node.canDelete) items.push({
      id: 'delete', label: t('knowledge.trash'), icon: <Trash2 />, danger: true, separated: true,
      action: action(() => setRemoving(node)),
    })
    if (accountId && node.canRemoveShare) items.push({
      id: 'remove-share', label: t('library.removeShare'), icon: <Unlink2 />, danger: true, separated: true,
      action: action(() => {
        anchor.focus({ preventScroll: true })
        setLeavingShare(node)
      }),
    })
    return items
  }
  return (
    <section className="node-browser workspace-page" {...dropHandlers} onKeyDown={event => {
      if (!selecting || selection.busy || chat.busy || event.key !== 'Escape' || event.defaultPrevented || event.nativeEvent.isComposing) return
      const target = event.target
      if (!(target instanceof Element) || !event.currentTarget.contains(target) ||
        target.closest('input:not([type="checkbox"]), textarea, [contenteditable], dialog, [role="menu"]')) return
      event.preventDefault()
      clearSelection()
    }}>
      <LibraryToolbar navigation={navigation} revision={revision} writable={writable} uploadFiles={uploadFiles}
        setCreate={setCreate} openShared={openShared} trash={trash} />
      {dragging && <div className="library-drop-target">
        <Upload aria-hidden="true" />
        <span>{t('library.drop', { name: parent?.name || t('app.library') })}</span>
      </div>}
      <LibraryResults navigation={navigation}
        menuId={rowMenu?.node.id} showActions={showActions} chat={chat}
        move={() => setRelocate({mode: 'move-selection', nodes: selectedNodes})} />
      {selection.status && <span className="library-file-deletion-status" role="status">{selection.status}</span>}
      {selection.action && <ConfirmAction action={selection.action} close={selection.close} />}
      {create === 'memory' && <CreateMemoryDialog parentId={parent?.id || 'root'} close={() => setCreate('')} created={node => {
        setCreate('')
        open(node)
      }} />}
      {create === 'page' && <PageForm parentId={parent?.id || 'root'} close={() => setCreate('')} saved={page => {
        setCreate('')
        refresh()
        navigate({pageId: page.id})
      }} />}
      {((create && create !== 'memory' && create !== 'page') || rename) && (
        <Dialog title={rename ? t('common.rename') : t('library.newType', { type: nodeLabels[create] })} close={() => { setCreate(''); setRename(undefined) }}>
          <form className="work-form" onSubmit={(e) => { e.preventDefault(); void submit(e.currentTarget) }}>
            <label>{t('common.name')}<input autoFocus name="name" required defaultValue={rename?.name || ''} /></label>
            <button className="primary" disabled={busy}>{t('common.save')}</button>
          </form>
        </Dialog>
      )}
      {rowMenu && (
        <SidebarMenu label={libraryNodeTitle(rowMenu.node)} anchor={rowMenu.anchor}
          align={navigation.layout === 'grid' ? 'start' : 'end'} className={navigation.layout === 'grid' ? 'library-grid-menu' : undefined}
          clipWithin=".node-results" preferAbove={rowMenu.preferAbove} close={() => setRowMenu(undefined)}
          items={rowActions(rowMenu.node, rowMenu.anchor)} />
      )}
      {relocate && (
        <LibraryDestination
          action={relocate}
          close={() => setRelocate(undefined)}
          saved={() => {
            if (relocate.mode === 'move-selection') selection.clear()
            setRelocate(undefined)
            refresh()
          }}
        />
      )}
      {removing && (
        <ConfirmAction
          action={{
            title: t('knowledge.trash'),
            description: t('knowledge.confirmTrash', { title: libraryNodeTitle(removing) }),
            label: t('knowledge.trash'),
            danger: true,
            run: async () => {
              checkHttpResponse(await libraryRequest('entry', { id: removing.id }, { method: 'DELETE' }))
              refresh()
            },
          }}
          close={() => setRemoving(undefined)}
        />
      )}
      {accountId && leavingShare && <RemoveLibraryShareDialog accountId={accountId}
        entryId={leavingShare.id} name={libraryNodeTitle(leavingShare)} close={() => setLeavingShare(undefined)} />}
      {sharing && <LibraryShareDialog node={sharing} close={() => setSharing(undefined)} />}
    </section>
  )
}
