import { DocumentWorkspace } from './document-workspace'
import { useCallback, useEffect, useRef, useState } from 'react'
import { ChevronDown, Download, Info, Share2, Star, X } from 'lucide-react'
import { downloadResource } from './api'
import { formatAccountTime } from './account-time'
import { useErrorReporter } from './error-provider'
import { errorMessage } from './errors'
import { InlineFilePreview } from './file-preview'
import { fileTypeLabel } from './file-preview-types'
import { libraryFileID } from './library-id'
import { NodeIcon } from './library-node-icon'
import { SidebarMenu } from './sidebar-menu'
import { formatBytes } from './workspace'
import { usePreferences } from './preferences'
import { LibraryShareDialog, libraryShareLabel } from './library-share'
import { MemoryEditor } from './memory-editor'
import { roleLabel } from './storage-members'
import { SkillEditor } from './skill-editor'
import {
  changeFavorite,
  libraryJSON,
  libraryNodeTitle,
  libraryTrail,
  nodeLabels,
  librarySourceLabels,
  notifyLibraryChanged,
  unknownLibraryOwner,
  type LibraryNode,
} from './library-nodes'

function fileURL(id: string) {
  const url = new URL(location.href)
  if (id) url.searchParams.set('file', id)
  else url.searchParams.delete('file')
  return url
}

function currentFileID() {
  return libraryFileID(new URLSearchParams(location.search).get('file')) || ''
}
type FileConversation = { id: string; title: string }
export function useFileConversations(id: string, referenceRevision?: bigint) {
  const [result, setResult] = useState<{id: string; refs?: FileConversation[]; refIssue: string}>()
  useEffect(() => {
    setResult(previous => previous?.id === id ? previous : undefined)
    if (!id) return
    const controller = new AbortController()
    void libraryJSON<{ conversations: FileConversation[] }>('references', { id }, { signal: controller.signal })
      .then((value) => {
        if (!controller.signal.aborted) setResult({id, refs: value.conversations ?? [], refIssue: ''})
      })
      .catch((reason) => {
        if (controller.signal.aborted) return
        const refIssue = errorMessage(reason)
        setResult(previous => ({id, refs: previous?.id === id ? previous.refs : undefined, refIssue}))
      })
    return () => controller.abort()
  }, [id, referenceRevision])
  const current = result?.id === id ? result : undefined
  return {refs: current?.refs, refIssue: current?.refIssue ?? ''}
}
export function useLibraryViewer() {
  const [selection, setSelection] = useState(() => ({id: currentFileID()}))
  const currentSelection = useRef(selection)
  const {id} = selection
  const [node, updateNode] = useState<LibraryNode>()
  const [dirty, updateDirty] = useState(false)
  const dirtyRef = useRef(false)
  const setNode = useCallback((value: LibraryNode) => {
    updateNode(previous => currentSelection.current === selection ? value : previous)
  }, [selection])
  const setDirty = useCallback((value: boolean) => {
    if (currentSelection.current !== selection) return
    dirtyRef.current = value
    updateDirty(value)
  }, [selection])
  const confirmLeave = useCallback(() => !dirtyRef.current || window.confirm('放弃尚未保存的更改？'), [])
  const reset = useCallback((id: string) => {
    const next = {id}
    currentSelection.current = next
    dirtyRef.current = false
    updateNode(undefined)
    updateDirty(false)
    setSelection(next)
  }, [])
  const suspend = () => {
    if (!confirmLeave()) return false
    reset('')
    return true
  }
  const restore = () => reset(currentFileID())
  const close = useCallback(() => {
    if (!confirmLeave()) return false
    history.replaceState(history.state, '', fileURL(''))
    reset('')
    return true
  }, [confirmLeave, reset])
  useEffect(() => {
    function open(e: Event) {
      const next = libraryFileID((e as CustomEvent<string>).detail)
      if (!next || next === id || !confirmLeave()) return
      history.pushState(history.state, '', fileURL(next))
      reset(next)
    }
    function pop() {
      const next = currentFileID()
      if (next === id) return
      if (!confirmLeave()) {
        history.pushState(history.state, '', fileURL(id))
        return
      }
      reset(next)
    }
    window.addEventListener('clara:open-file', open)
    window.addEventListener('popstate', pop)
    return () => {
      window.removeEventListener('clara:open-file', open)
      window.removeEventListener('popstate', pop)
    }
  }, [id, reset, confirmLeave])
  useEffect(() => {
    if (!dirty) return
    const unload = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ''
    }
    window.addEventListener('beforeunload', unload)
    return () => window.removeEventListener('beforeunload', unload)
  }, [dirty])
  return { id, node, setNode, dirty, setDirty, close, suspend, restore }
}
export function LibraryFileView({
  viewer,
  openChat,
}: {
  viewer: ReturnType<typeof useLibraryViewer> & ReturnType<typeof useFileConversations>
  openChat: (id: string) => void
}) {
  const { id, node, setNode, setDirty, refs, refIssue, close } = viewer
  const report = useErrorReporter()
  const { timezone } = usePreferences()
  const [issue, setIssue] = useState('')
  const [attempt, setAttempt] = useState(0)
  const [saving, setSaving] = useState(false)
  const [skillSize,setSkillSize]=useState<number>()
  const [toolbar, setToolbar] = useState<HTMLDivElement | null>(null)
  const [editActions, setEditActions] = useState<HTMLSpanElement | null>(null)
  const [zoomActions, setZoomActions] = useState<HTMLSpanElement | null>(null)
  const [details, setDetails] = useState(false)
  const [sharing, setSharing] = useState(false)
  const [menu, setMenu] = useState<HTMLButtonElement>()
  const titleButton = useRef<HTMLButtonElement>(null)
  const detailsHeading = useRef<HTMLHeadingElement>(null)
  const [locationLabel, setLocationLabel] = useState('')
  const memory = node?.kind === 'memory' && node.scope === 'index'
  const title = node ? libraryNodeTitle(node) : '文件'
  const detailsLabel = memory ? '记忆详情' : '文件详情'
  const shareLabel = libraryShareLabel(node)
  useEffect(() => {
    if (details) detailsHeading.current?.focus({preventScroll: true})
  }, [details])
  useEffect(() => {
    if (!details || !node) return
    const controller = new AbortController()
    setLocationLabel('')
    if (node.hidden) setLocationLabel('当前会话')
    else
      void libraryTrail(node.id, controller.signal, node)
        .then((trail) => {
          if (!controller.signal.aborted)
            setLocationLabel(['资料空间', ...trail.slice(0, -1).map((item) => item.name)].join(' / '))
        })
        .catch(() => {
          if (!controller.signal.aborted) setLocationLabel('无法读取位置')
        })
    return () => controller.abort()
  }, [details, node])
  useEffect(() => {
    const controller = new AbortController()
    setIssue('')
    void libraryJSON<LibraryNode>('entry', { id }, { signal: controller.signal })
      .then((n) => {
        if (!controller.signal.aborted) setNode(n)
      })
      .catch((e) => {
        if (!controller.signal.aborted) setIssue(errorMessage(e))
      })
    return () => controller.abort()
  }, [id, attempt, setNode])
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
    void downloadResource(
      node.kind === 'skill'
        ? {
            kind: 'pack_zip',
            entryId: node.packId,
            ids: [(node.relativePath || node.path).replace(/^\//, '')],
            name: node.name + '.zip',
          }
        : { kind: 'library', entryId: id, name: memory ? memoryName : node.name }
    ).catch(report)
  }
  return (
    <section className="library-file-view" aria-label={memory ? '记忆编辑器' : '文件预览'} data-details={details || undefined}>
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
                id: 'favorite', label: node.favorite ? '取消收藏' : '收藏', icon: <Star />,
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
            aria-label={memory ? '下载记忆' : node?.kind === 'skill' ? '下载技能' : '下载文件'}
            disabled={!node || saving}
            onClick={download}
          >
            <Download />
            {node?.kind === 'skill' && <span className="node-action-label">下载技能</span>}
          </button>
          {shareLabel && (
            <button className="chip" aria-label={shareLabel} onClick={() => setSharing(true)}>
              <Share2 />
              <span className="node-action-label">{shareLabel}</span>
            </button>
          )}
          <span className="node-edit-actions" ref={setEditActions} />
          <button className="icon" aria-label={memory ? '关闭记忆' : '关闭文件'} disabled={saving} onClick={close}>
            <X />
          </button>
      </>}>
      <div className="node-view-body">
        <div className="node-view-main">
          {node ? node.kind === 'skill' ? (
            <SkillEditor toolbar={toolbar} savedSizeChanged={setSkillSize} busy={saving} setBusy={setSaving} actions={editActions}
              zoomActions={zoomActions} node={node} dirtyChanged={setDirty} />
          ) : memory ? (
            <MemoryEditor toolbar={toolbar} actions={editActions} node={node} busy={saving} setBusy={setSaving} dirtyChanged={setDirty} updated={setNode} />
          ) : (
            <InlineFilePreview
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
              {issue || '正在打开文件…'}
              {issue && <button className="chip" onClick={() => setAttempt((n) => n + 1)}>重试</button>}
            </div>
          )}
        </div>
        {details && node && (
        <aside className="node-details" aria-labelledby="library-file-details">
          <header>
            <h2 ref={detailsHeading} id="library-file-details" tabIndex={-1}>{detailsLabel}</h2>
            <button className="icon" aria-label="关闭详情" onClick={closeDetails}>
              <X />
            </button>
          </header>
          <h3>{title}</h3>
          <p>{locationLabel}</p>
          <dl>
            {node.source && (
              <>
                <dt>来源</dt>
                <dd>{librarySourceLabels[node.source] || node.source}</dd>
              </>
            )}
            <dt>类型</dt>
            <dd>
              {node.scope === 'index'
                ? '长期记忆'
                : node.kind === 'skill' ? nodeLabels.skill : fileTypeLabel(node.name, node.mime)}
            </dd>
            <dt>最近更新</dt>
            <dd>{formatAccountTime(node.modifiedAt, timezone)}</dd>
            <dt>创建时间</dt>
            <dd>{formatAccountTime(node.createdAt, timezone)}</dd>
            <dt>所有者</dt>
            <dd>{node.role === 'owner' && (!node.ownerName || node.ownerName === node.ownerId)
              ? '你' : node.ownerName || (!node.scope ? unknownLibraryOwner : '')}</dd>
            <dt>大小</dt>
            <dd>{node.kind==='skill' && skillSize===undefined?'…':formatBytes(BigInt(skillSize ?? node.size ?? 0))}</dd>
            <dt>你的权限</dt>
            <dd>{roleLabel[node.role] || node.role}</dd>
          </dl>
          <h3>引用此文件的会话</h3>
          {refIssue ? (
            <p role="alert">{refIssue}</p>
          ) : !refs ? (
            <p>正在读取…</p>
          ) : refs.length ? (
            refs.map((r) => (
              <button key={r.id} className="nav-row" onClick={() => openChat(r.id)}>
                {r.title || '会话'}
              </button>
            ))
          ) : (
            <p>暂无引用</p>
          )}
        </aside>
        )}
      </div>
      </DocumentWorkspace>
      {sharing && node && <LibraryShareDialog node={node} close={() => setSharing(false)} />}
    </section>
  )
}
