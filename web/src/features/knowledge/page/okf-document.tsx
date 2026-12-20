import { lazy, Suspense, useEffect, useRef, useState, type Ref } from 'react'
import { createPortal } from 'react-dom'
import { Code, ConnectError } from '@connectrpc/connect'
import { usePanel } from '../../../shared/ui/forms/panels'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { usePwaUpdateGuard } from '../../../app/pwa/pwa-context'
import { knowledgeApi } from '../knowledge-api'
import type { KnowledgePage } from '../../../rpc/cloud/v1/pages_pb'
import { DocumentHeader } from '../../documents/document-header'
import type { MarkdownEditorHandle } from '../../documents/editor/markdown-editor'
import type { EditorProps } from '../../documents/editor/use-markdown-session'
import type { WikiSyncStatus } from '../../documents/editor/wiki-collaboration'
import { usePageMetadata } from './knowledge-page-metadata'
import { notifyLibraryChanged, type LibraryNode } from '../../library/library-nodes'
import '../knowledge-spaces.css'

const MarkdownEditor = lazy(() => import('../../documents/editor/markdown-editor'))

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
  const message = sync?.error || (sync?.connection === 'offline' ? '协作连接已断开，正在重连' :
    sync?.source?.conflict ? '原文有同步冲突' : sync?.draft !== undefined ? '有待处理的本地草稿' :
    metadata.busy ? '正在保存属性…' : sync?.dirty ? '正在同步…' :
    sync?.connection === 'live' ? writable ? '已同步' : '只读' : '正在连接…')
  const problem = !!(sync?.error || sync?.source?.conflict || sync?.draft !== undefined || sync?.connection === 'offline')
  const viewers = sync?.viewers ?? []
  const agents = viewers.filter(person => person.agent && !sync?.cursors?.some(cursor => cursor.clientId === person.clientId))
  const people = viewers.filter(person => !person.agent).length
  const names = viewers.map(person => person.name).join('、')
  const status = page && <span className="wiki-sync-state" data-status={problem ? 'error' : dirty ? 'pending' : 'ready'}
    role="status" title={[message,names].filter(Boolean).join(' · ')}>
    <span className="wiki-sync-dot" /><span className="wiki-sync-copy">{message}</span>
    {!!agents.length && <span className="wiki-agent-edit">{agents.map(person => person.name).join('、')} 正在编辑</span>}
    {!!people && <span className="wiki-online" aria-label={names}>{people + 1} 人</span>}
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
    {busy ? '正在读取文档…' : <>{error || '无法访问此文档'}<button className="chip" onClick={() => void reloadAccess()}>重新读取</button></>}
  </div>
  const label = page.kind === 'skill' ? '技能' : page.kind === 'memory' ? '记忆' : '页面'
  return <>
    <DocumentHeader value={page} editor={metadata} readOnly={!writable} canRename={page.canRename} titleLabel={label + '标题'}
      descriptionLabel={label + '描述'} tagLabel="新标签" viewers={viewers} presence={cursor => editor.current?.presence(cursor)} />
    {(sync?.error || sync?.connection === 'offline') && <p className="wiki-sync-alert" role="status">{message}</p>}
    <div ref={canvas} className="wiki-canvas">
      <Suspense fallback={<p role="status" className="wiki-state">正在加载编辑器…</p>}>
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
