import { usePageRevision } from '../../../../web/src/shared/api/page-events'
import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { t } from '../../../../web/src/shared/i18n'
import { exportArchive } from '../uploads/archives'
import { LibraryFileDetails } from './library-file-details'
import type { useFileConversations, useLibraryViewer } from './use-library-viewer'
import { DocumentWorkspace } from '@clara/documents/web/document-workspace'
import { useStorageWatch } from '@clara/sharing/web/storage-sharing-data'
import { useCallback, useEffect, useRef, useState } from 'react'
import { ChevronDown, Download, Info, Share2, Star, X } from 'lucide-react'
import { downloadResource } from '../../../../web/src/shared/api/transfers'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { InlineFilePreview } from '@clara/documents/web/inline-file-preview'
import { NodeIcon } from '../browser/library-node-icon'
import { SidebarMenu } from '../../../../web/src/shared/ui/sidebar-menu'
import { LibraryShareDialog, libraryShareLabel } from '../library-share'
import { LibraryOKFEditor } from '@clara/knowledge/web/page/okf-document'
import { SkillEditor } from '../assets/skill-editor'
import { changeFavorite, libraryJSON, libraryNodeTitle, notifyLibraryChanged, type LibraryNode } from '../library-nodes'

export function LibraryFileView({
  viewer,
  accountId,
  openChat,
}: {
  accountId: string
  viewer: ReturnType<typeof useLibraryViewer> & ReturnType<typeof useFileConversations>
  openChat: (id: string) => void
}) {
  const { id, node, setNode, setDirty, refs, refIssue, close } = viewer
  const report = useErrorReporter()
  const [issue, setIssue] = useErrorMessage()
  const [attempt, setAttempt] = useState(0)
  const [saving, setSaving] = useState(false)
  const refresh = useCallback(() => setAttempt(n => n + 1), [])
  const revision = usePageRevision(['sharing', 'library'])
  const editing = viewer.dirty || saving
  useStorageWatch(node?.shareId, refresh, !!node?.shareId)
  const [skillSize,setSkillSize]=useState<number>()
  const [toolbar, setToolbar] = useState<HTMLDivElement | null>(null)
  const [editActions, setEditActions] = useState<HTMLSpanElement | null>(null)
  const [zoomActions, setZoomActions] = useState<HTMLSpanElement | null>(null)
  const [details, setDetails] = useState(false)
  const [sharing, setSharing] = useState(false)
  const [menu, setMenu] = useState<HTMLButtonElement>()
  const titleButton = useRef<HTMLButtonElement>(null)
  const memory = node?.kind === 'memory'
  const title = node ? libraryNodeTitle(node) : t('documents.file')
  const detailsLabel = memory ? t('library.memoryDetails') : t('library.details')
  const shareLabel = libraryShareLabel(node)
  useEffect(() => {
    if (editing) return
    const controller = new AbortController()
    setIssue(undefined)
    void libraryJSON<LibraryNode>('entry', { id }, { signal: controller.signal })
      .then((n) => {
        if (!controller.signal.aborted) setNode(n)
      })
      .catch((e) => {
        if (controller.signal.aborted) return
        if (e?.status === 403 || e?.status === 404) {
          close()
          report(e)
        } else setIssue(e)
      })
    return () => controller.abort()
  }, [id, attempt, setNode, revision, editing, close, report])
  function closeDetails() {
    setDetails(false)
    titleButton.current?.focus({preventScroll: true})
  }
  useEffect(() => {
    function keys(e: KeyboardEvent) {
      if (
        e.key !== 'Escape' ||
        e.defaultPrevented || saving || menu ||
        document.querySelector('dialog[open], .sidebar-popup-panel[role="menu"]') ||
        (e.target as Element)?.closest('.knowledge-chat-window[data-expanded="true"]')
      )
        return
      if (details) closeDetails()
      else close()
      e.preventDefault()
    }
    window.addEventListener('keydown', keys)
    return () => window.removeEventListener('keydown', keys)
  }, [close, menu, details, saving])
  function download() {
    if (!node) return
    const memoryName = /\.md$/i.test(title) ? title : title + '.md'
    if (node.kind === 'skill') {
      void exportArchive([node]).catch(report)
      return
    }
    void downloadResource(
      { kind: 'library', entryId: id, name: memory ? memoryName : node.name }
    ).catch(report)
  }
  return (
    <section className="library-file-view" aria-label={memory ? t('library.memoryEditor') : t('library.preview')} data-details={details || undefined}>
      <DocumentWorkspace local busy={saving} toolbar={setToolbar} title={
        <div className="node-title-menu">
          <button ref={titleButton} className="wiki-title-menu" aria-haspopup="menu" aria-expanded={!!menu}
            disabled={!node} onClick={(event) => setMenu(menu ? undefined : event.currentTarget)}>
            <NodeIcon kind={node?.kind || ''} />
            <span>{title}</span>
            <ChevronDown aria-hidden="true" />
          </button>
          {menu && node && (
            <SidebarMenu anchor={menu} label={title} close={() => setMenu(undefined)} items={[
              {id: 'details', label: detailsLabel, icon: <Info />, action: () => {setDetails(true); setMenu(undefined)}},
              ...(!node.hidden ? [{
                id: 'favorite', label: node.favorite ? t('library.unfavorite') : t('library.favorites'), icon: <Star />,
                action: () => {
                  setMenu(undefined)
                  titleButton.current?.focus({preventScroll: true})
                  void changeFavorite(node).then(() => {
                    setNode({ ...node, favorite: !node.favorite })
                    notifyLibraryChanged()
                  }).catch(report)
                },
              }] : []),
            ]} />
          )}
        </div>
      } actions={<>
          <span className="node-zoom-actions" ref={setZoomActions} />
          <button
            className="chip"
            aria-label={memory ? t('library.downloadMemory') : node?.kind === 'skill' ? t('library.downloadSkill') : t('documents.downloadFile')}
            disabled={!node || saving}
            onClick={download}
          >
            <Download />
            {node?.kind === 'skill' && <span className="node-action-label">{t('library.downloadSkill')}</span>}
          </button>
          {shareLabel && (
            <button className="chip" aria-label={shareLabel} onClick={() => setSharing(true)}>
              <Share2 />
              <span className="node-action-label">{shareLabel}</span>
            </button>
          )}
          <span className="node-edit-actions" ref={setEditActions} />
          <button className="icon" aria-label={memory ? t('library.closeMemory') : t('library.closeFile')} disabled={saving} onClick={close}>
            <X />
          </button>
      </>}>
      <div className="node-view-body">
        <div className="node-view-main">
          {node ? node.kind === 'skill' ? (
            <SkillEditor accountId={accountId} updated={setNode} toolbar={toolbar} savedSizeChanged={setSkillSize} busy={saving} setBusy={setSaving} actions={editActions}
              zoomActions={zoomActions} node={node} dirtyChanged={setDirty} />
          ) : memory || node.kind === 'page' ? (
            <div className="node-preview-content memory-editor workspace-page">
              <LibraryOKFEditor toolbar={toolbar} accountId={accountId} node={node} actions={editActions} updated={setNode}
                dirtyChanged={setDirty} resources={{path:node.path}} />
            </div>
          ) : (
            <InlineFilePreview
              key={node.modifiedAt}
              initialGrant={viewer.grant}
              toolbar={toolbar}
              saving={saving}
              actions={editActions}
              zoomActions={zoomActions}
              setSaving={setSaving}
              node={node}
              file={{ path: node.path, name: node.name, mime: node.mime, size: node.size }}
              dirtyChanged={setDirty}
              close={close}
              report={report}
              onSaved={() => {
                notifyLibraryChanged()
                setAttempt((n) => n + 1)
              }}
            />
          ) : (
            <div className="node-empty" role="status">
              {issue || t('documents.opening')}
              {issue && <button className="chip" onClick={() => setAttempt((n) => n + 1)}>{t('common.retry')}</button>}
            </div>
          )}
        </div>
        {details && node && (
          <LibraryFileDetails node={node} title={title} detailsLabel={detailsLabel} skillSize={skillSize} refs={refs}
            refIssue={refIssue} openChat={openChat} closeDetails={closeDetails} />
        )}
      </div>
      </DocumentWorkspace>
      {sharing && node && <LibraryShareDialog node={node} close={() => setSharing(false)} />}
    </section>
  )
}
