import { t } from '../../../../web/src/shared/i18n'
import { lazy, Suspense, useEffect, useRef, useState, type Ref } from 'react'
import { createPortal } from 'react-dom'
import { Code, ConnectError } from '@connectrpc/connect'
import { usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { usePwaUpdateGuard } from '../../../../web/src/app/pwa/pwa-context'
import { knowledgeApi } from '../knowledge-api'
import type { KnowledgePage } from '../../../../web/src/rpc/cloud/v1/pages_pb'
import { DocumentHeader } from '@clara/documents/web/document-header'
import type { MarkdownEditorHandle } from '@clara/documents/web/editor/markdown-editor'
import type { EditorProps } from '@clara/documents/web/editor/use-markdown-session'
import type { WikiSyncStatus } from '@clara/documents/web/editor/wiki-collaboration'
import { usePageMetadata } from './knowledge-page-metadata'
import { notifyLibraryChanged, type LibraryNode } from '@clara/storage/web/library-nodes'
import '../knowledge-spaces.css'

const MarkdownEditor = lazy(() => import('@clara/documents/web/editor/markdown-editor'))

export function useOKFDocument(pageId: string) {
  const {data,busy,error,refresh} = usePanel(signal => knowledgeApi.getPage({pageId},{signal}))
  const [updated,setUpdated] = useState<KnowledgePage>()
  const [sync,setSync] = useState<WikiSyncStatus>()
  const [revoked,setRevoked] = useState(false)
  const editor = useRef<MarkdownEditorHandle>(null)
  const report = useErrorReporter()
  const page = revoked || error ? undefined : updated ?? data
  const writable = page?.role === 'owner' || page?.role === 'editor'
  const metadata = usePageMetadata({
    page, writable, revision:sync?.revision,
    update(latest) {
      applyMetadata(latest)
      notifyLibraryChanged()
    },
    accessError(reason) {
      if ([Code.NotFound,Code.PermissionDenied,Code.Unauthenticated].includes(ConnectError.from(reason).code)) reloadAccess()
      else report(reason)
    },
  })
  const dirty = !!page && (!!sync?.dirty || (writable && (metadata.dirty || metadata.busy)))
  usePwaUpdateGuard({dirty, busy:metadata.busy})
  function applyMetadata(latest: KnowledgePage) {
    setUpdated(previous => {
      const current = previous ?? data
      return current && current.sessionId === latest.sessionId && current.metadataRevision > latest.metadataRevision
        ? current : latest
    })
  }
  async function reloadAccess() {
    setRevoked(true)
    setUpdated(undefined)
    setSync(undefined)
    await refresh()
    setRevoked(false)
  }
  const message = sync?.error || (sync?.connection === 'offline' ? t('knowledge.disconnected') :
    sync?.source?.conflict ? t('knowledge.conflict') : sync?.draft !== undefined ? t('knowledge.draft') :
    metadata.busy ? t('knowledge.savingMetadata') : sync?.dirty ? t('knowledge.syncing') :
    sync?.connection === 'live' ? writable ? t('knowledge.synced') : t('knowledge.readOnly') : t('app.connecting'))
  const problem = !!(sync?.error || sync?.source?.conflict || sync?.draft !== undefined || sync?.connection === 'offline')
  const viewers = sync?.viewers ?? []
  const agents = viewers.filter(person => person.agent && !sync?.cursors?.some(cursor => cursor.clientId === person.clientId))
  const people = viewers.filter(person => !person.agent).length
  const names = viewers.map(person => person.name).join(t('shared.listSeparator'))
  const status = page && <span className="wiki-sync-state" data-status={problem ? 'error' : dirty ? 'pending' : 'ready'}
    role="status" title={[message,names].filter(Boolean).join(' · ')}>
    <span className="wiki-sync-dot" /><span className="wiki-sync-copy">{message}</span>
    {!!agents.length && <span className="wiki-agent-edit">{t('knowledge.editing', { names: agents.map(person => person.name).join(t('shared.listSeparator')) })}</span>}
    {!!people && <span className="wiki-online" aria-label={names}>{t('knowledge.people', { count: people + 1 })}</span>}
  </span>
  return {page, editor, writable, metadata, dirty, sync, setSync, applyMetadata, reloadAccess, busy, error, message, status, viewers}
}

type EditorOptions = Pick<EditorProps, 'toolbar' | 'onLink' | 'resources'> & {accountId: string}

export function OKFDocument({document, canvas, ...props}: EditorOptions & {
  document: ReturnType<typeof useOKFDocument>
  canvas?: Ref<HTMLDivElement>
}) {
  const {page, editor, writable, metadata, setSync, viewers, applyMetadata, reloadAccess, busy, error, sync, message} = document
  if (!page) return <div className="wiki-state" role="status">
    {busy ? t('documents.loadingDocument') : <>{error || t('knowledge.access')}<button className="chip" onClick={() => void reloadAccess()}>{t('connections.reload')}</button></>}
  </div>
  const label = page.kind === 'skill' ? t('knowledge.skill') : page.kind === 'memory' ? t('knowledge.memory') : t('knowledge.page')
  return <>
    <DocumentHeader value={page} editor={metadata} readOnly={!writable} canRename={page.canRename} titleLabel={t('knowledge.itemTitle', { label })}
      descriptionLabel={t('knowledge.itemDescription', { label })} tagLabel={t('knowledge.newTag')} viewers={viewers} presence={cursor => editor.current?.presence(cursor)} />
    {(sync?.error || sync?.connection === 'offline') && <p className="wiki-sync-alert" role="status">{message}</p>}
    <div ref={canvas} className="wiki-canvas">
      <Suspense fallback={<p role="status" className="wiki-state">{t('knowledge.loading')}</p>}>
        <MarkdownEditor {...props} ref={editor} page={page} editable={writable} onStatus={setSync}
          onSnapshot={applyMetadata} onRevoked={() => void reloadAccess()} />
      </Suspense>
    </div>
  </>
}

export function LibraryOKFEditor({node, actions, dirtyChanged, updated, ...props}: EditorOptions & {
  node: LibraryNode
  actions: HTMLElement | null
  dirtyChanged: (dirty: boolean) => void
  updated: (node: LibraryNode) => void
}) {
  const document = useOKFDocument(node.id)
  const {page,dirty,status} = document
  useEffect(() => {
    dirtyChanged(dirty)
    return () => dirtyChanged(false)
  }, [dirty,dirtyChanged])
  useEffect(() => {
    if (!page || (page.title === (node.title || node.name) && page.role === node.role)) return
    const name = page.kind === 'skill' ? page.title : page.title + '.md'
    updated({...node, title:page.title, name, path:node.path.slice(0,node.path.lastIndexOf('/') + 1) + name, role:page.role})
  }, [page,node,updated])
  return <>
    {actions && createPortal(status,actions)}
    <OKFDocument {...props} document={document} />
  </>
}
