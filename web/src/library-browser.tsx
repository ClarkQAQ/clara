import { useEffect, useRef, useState, type ReactNode } from 'react'
import {
  ArrowUpRight,
  Bell,
  ChevronRight,
  Copy,
  Download,
  Folder,
  FolderInput,
  Grid2X2,
  List,
  ListFilter,
  MoreHorizontal,
  Plus,
  Share2,
  Star,
  Trash2,
  Unlink2,
  Upload,
  WandSparkles,
} from 'lucide-react'
import { NodeIcon } from './library-node-icon'
import { completeResourceUpload, downloadResource, libraryRequest, prepareDownload, uploadResource } from './api'
import { formatAccountDateTime, relativeAccountTime } from './account-time'
import { Checkbox } from './checkbox'
import { checkHttpResponse, DisplayError, errorMessage } from './errors'
import { useStartUpload } from './upload-tasks'
import { isChatReference, useComposerLibrary, type ComposerLibrarySelection } from './composer-library'
import { useErrorReporter } from './error-provider'
import { ConfirmAction, Dialog } from './dialog'
import { downloadPack, isPackKind, uploadLibraryZip } from './library-api'
import { FileSelectionActions, useFileDeletion } from './library-file-selection'
import { libraryFileID } from './library-id'
import { LibraryShareDialog, RemoveLibraryShareDialog, libraryShareLabel } from './library-share'
import { CreateMemoryDialog } from './memory-editor'
import { usePreferences } from './preferences'
import { SidebarMenu, type SidebarMenuItem } from './sidebar-menu'
import { TooltipButton, useControlTooltip } from './tooltip'
import {
  changeFavorite,
  libraryJSON,
  libraryNodeTitle,
  libraryTrail,
  notifyLibraryChanged,
  mutation,
  nodeLabels,
  openLibraryFile,
  unknownLibraryOwner,
  type LibraryNode,
} from './library-nodes'
import type { KnowledgeRoute } from './knowledge-route'
import { useScrollContinuation } from './use-scroll-continuation'
import { WorkspaceBreadcrumbs, WorkspaceCreateButton, WorkspacePageHeader, WorkspacePageSearch } from './workspace-page'
import { formatBytes, LibraryStorageUsage } from './workspace'

type Notice = { id: string; title: string; createdAt: number; entryId: string; read: boolean }
type NodeList = { entries: LibraryNode[]; nextCursor: string }

type ManagedNode = LibraryNode & { canCopy?: boolean; canMove?: boolean; canRename?: boolean; canDelete?: boolean }
type Relocation = { mode: 'copy' | 'move'; node: LibraryNode } | { mode: 'move-selection'; nodes: LibraryNode[] }

const categories = [
  ['spaces', '空间'], ['skills', '技能'], ['stickers', '贴纸'], ['memory', '记忆'], ['media', '媒体'], ['documents', '文档'],
] as const

const sourceOptions: [string, string, ReactNode?][] = [
  ['', '所有来源'],
  ['created', '已创建', <Plus aria-hidden="true" />],
  ['uploaded', '已上传', <Upload aria-hidden="true" />],
  ['generated', '生成的文件', <WandSparkles aria-hidden="true" />],
]

function selectable(node: LibraryNode) {
  return !node.hidden && (isChatReference(node) || (node.role === 'owner' && !node.scope))
}

function NodeSkeletonRows({ count }: { count: number }) {
  return Array.from({ length: count }, (_, index) => (
    <li key={index} className="node-skeleton" aria-hidden="true">
      <span className="node-item">
        <span className="node-thumbnail" />
        <span className="node-skeleton-text"><span /><span /></span>
      </span>
    </li>
  ))
}

function LibraryThumbnail({ node }: { node: LibraryNode }) {
  const preview = useRef<HTMLSpanElement>(null)
  const [image, setImage] = useState('')
  useEffect(() => {
    const target = preview.current
    if (!target || typeof IntersectionObserver === 'undefined' || node.kind !== 'image' || node.size > 1024 * 1024 || !node.size) return
    const request = new AbortController()
    const observer = new IntersectionObserver(([entry]) => {
      if (!entry?.isIntersecting) return
      observer.disconnect()
      void prepareDownload({ kind: 'library', entryId: node.id }, 'preview', request.signal)
        .then((grant) => {
          if (!request.signal.aborted && grant.contentType.startsWith('image/')) setImage(grant.url)
        }).catch(() => {})
    })
    observer.observe(target)
    return () => {
      observer.disconnect()
      request.abort()
    }
  }, [node.id, node.kind, node.size, node.modifiedAt])
  return <span className="node-thumbnail" ref={preview}>
    {image ? <img src={image} alt="" loading="lazy" onError={() => setImage('')} /> : <NodeIcon kind={node.kind} />}
  </span>
}

function LibraryItemButton({ node, title, timezone, ownerLabel, pressed, disabled, onClick }: {
  node: LibraryNode
  title: string
  timezone: string
  ownerLabel: string
  pressed?: boolean
  disabled: boolean
  onClick: () => void
}) {
  const stamp = useRef<HTMLTimeElement>(null)
  const exactTime = node.modifiedAt > 0 ? formatAccountDateTime(node.modifiedAt, timezone) : ''
  const tip = useControlTooltip({ tooltip: exactTime })
  const size = node.kind === 'folder' || node.kind === 'space' || node.kind === 'skill' || isPackKind(node.kind)
    ? '' : formatBytes(BigInt(node.size))
  return <>
    <button type="button" className="node-item" aria-pressed={pressed} disabled={disabled}
      aria-describedby={exactTime ? tip.id : undefined}
      onFocus={(event) => {
        if (stamp.current && event.currentTarget.matches(':focus-visible')) tip.show(stamp.current)
      }}
      onBlur={tip.hide}
      onClick={() => { tip.hide(); onClick() }}>
      <LibraryThumbnail node={node} />
      <span className="node-item-text">
        <span className="node-name">{title}</span>
        <small className="node-item-meta">
          <span>{nodeLabels[node.kind] || '文件'}</span>
          {exactTime && <span>· <time ref={stamp} dateTime={new Date(node.modifiedAt).toISOString()}
            onPointerEnter={tip.enter} onPointerLeave={tip.leave} onPointerDown={tip.hide}>
            {relativeAccountTime(node.modifiedAt)}
          </time></span>}
          {size && <span>· {size}</span>}
        </small>
        {ownerLabel && <small className="node-owner-mobile" title={ownerLabel}>{ownerLabel}</small>}
      </span>
    </button>
    {exactTime && !tip.open && <span id={tip.id} hidden>{exactTime}</span>}
    {tip.popover}
  </>
}

export function LibraryBrowser({
  navigate,
  trash,
  openShared,
  accountId,
  initialCategory = '',
  initialFolder = '',
  startChat,
}: {
  navigate: (route: KnowledgeRoute) => void
  trash: () => void
  openShared: () => void
  accountId?: string
  initialCategory?: string
  initialFolder?: string
  startChat: (selection: ComposerLibrarySelection) => void
}) {
  const report = useErrorReporter()
  const startUpload = useStartUpload()
  const { timezone } = usePreferences()
  const [trail, setTrail] = useState<LibraryNode[]>([])
  const parent = trail.at(-1)
  const [view, setView] = useState(initialCategory ? 'all' : 'recommended')
  const [category, setCategory] = useState(initialCategory)
  const layoutKey = 'clara:library-layout:' + (accountId ?? '')
  const [layout, setLayout] = useState(() => localStorage.getItem(layoutKey) === 'grid' ? 'grid' : 'list')
  const [q, setQ] = useState('')
  const [owner, setOwner] = useState('')
  const [source, setSource] = useState('')
  const [loaded, setLoaded] = useState<NodeList & { key: string }>()
  const [issue, setIssue] = useState<{key: string; message: string}>()
  const [moreIssue, setMoreIssue] = useState<{key: string; message: string}>()
  const [revision, setRevision] = useState(0)
  const [more, setMore] = useState(false)
  const [notices, setNotices] = useState<Notice[]>()
  const [rowMenu, setRowMenu] = useState<{ node: ManagedNode; anchor: HTMLButtonElement }>()
  const [rename, setRename] = useState<LibraryNode>()
  const [toolbarMenu, setToolbarMenu] = useState<{ type: 'create' | 'filter'; anchor: HTMLButtonElement }>()
  const [relocate, setRelocate] = useState<Relocation>()
  const [removing, setRemoving] = useState<LibraryNode>()
  const [leavingShare, setLeavingShare] = useState<LibraryNode>()
  const navigation = useRef<AbortController | undefined>(undefined)
  const menuRequest = useRef<AbortController | undefined>(undefined)
  const originKey = accountId ? 'clara-library-wiki-origin:' + accountId : ''
  const [restoringFolder, setRestoringFolder] = useState(() => Boolean(libraryFileID(
    initialFolder || new URLSearchParams(location.search).get('folder') || (!initialCategory && originKey && sessionStorage.getItem(originKey)) || ''
  )))
  const [create, setCreate] = useState('')
  const [sharing, setSharing] = useState<LibraryNode>()
  const [busy, setBusy] = useState(false)
  const [downloading, setDownloading] = useState(false)
  const downloadPending = useRef(false)
  const upload = useRef<HTMLInputElement>(null)
  const results = useRef<HTMLDivElement>(null)
  const moreButton = useRef<HTMLButtonElement>(null)
  const refresh = () => setRevision((n) => n + 1)
  const query = new URLSearchParams()
  query.set('parentId', parent?.id || 'root')
  if (q.trim()) query.set('q', q.trim())
  if (!parent) query.set('category', category || 'all')
  if (owner) query.set('owner', owner)
  if (source) query.set('source', source)
  if (!parent && view !== 'all' && (view !== 'recommended' || !q.trim())) query.set('view', view)
  const key = query.toString()
  const list = !restoringFolder && loaded?.key === key ? loaded : undefined
  const firstError = !restoringFolder && issue?.key === key ? issue.message : ''
  const nextError = moreIssue?.key === key ? moreIssue.message : ''
  const sentinel = useScrollContinuation(!!list?.nextCursor && !more && !nextError, next)
  const targets = (list?.entries || []).filter(selectable).map((node) => ({
    id: node.id,
    recursive: node.kind === 'folder',
  }))
  const selection = useFileDeletion(targets, refresh)
  const chat = useComposerLibrary(startChat, key)
  const selecting = selection.selected.length > 0
  const selectedById = new Map(list?.entries.filter(node => selection.ids.has(node.id)).map(node => [node.id, node]))
  const selectedNodes = [...selection.ids].flatMap(id => selectedById.get(id) ?? [])
  const focusID = selection.selected[0]?.id || targets[0]?.id
  useEffect(() => selection.clear(), [key])
  const request = useRef<{ key: string; controller: AbortController; paging: boolean }>(undefined)
  useEffect(() => { if (results.current) results.current.scrollTop = 0 }, [key])
  useEffect(() => {
    if (restoringFolder) return
    const controller = new AbortController()
    request.current = { key, controller, paging: false }
    setLoaded(undefined)
    setIssue(undefined)
    setMoreIssue(undefined)
    setMore(false)
    const params = new URLSearchParams(key)
    function load() {
      void libraryJSON<NodeList>('entries', Object.fromEntries(params), { signal: controller.signal })
        .then((value) => {
          if (controller.signal.aborted) return
          selection.retain(new Set(value.entries?.filter(selectable).map(node => node.id)))
          setLoaded({ ...value, key })
        })
        .catch((reason) => {
          if (!controller.signal.aborted) setIssue({key, message: errorMessage(reason)})
        })
    }
    const timer = params.has('q') ? window.setTimeout(load, 200) : undefined
    if (timer === undefined) load()
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [key, revision, restoringFolder])
  useEffect(() => {
    const changed = () => refresh()
    window.addEventListener('clara:library-changed', changed)
    return () => window.removeEventListener('clara:library-changed', changed)
  }, [])
  function folderURL(nodes: LibraryNode[], replace = false) {
    const url = new URL(location.href)
    const id = nodes.at(-1)?.id
    if (id) url.searchParams.set('folder', id)
    else url.searchParams.delete('folder')
    if (url.href !== location.href) history[replace ? 'replaceState' : 'pushState'](history.state, '', url.href)
  }
  function enterFolder(nodes: LibraryNode[]) {
    navigation.current?.abort()
    setRestoringFolder(false)
    setTrail(nodes)
    clearFilters()
    folderURL(nodes)
  }
  function clearFilters() {
    setQ('')
    setOwner('')
    setSource('')
  }
  function rootView(next: string) {
    enterFolder([])
    setCategory('')
    setView(next)
    dismissToolbarMenu(true)
  }
  function selectTab(id: string) {
    setView(id === 'recommended' ? id : 'all')
    setCategory(id === 'recommended' || id === 'all' ? '' : id)
  }
  function changeLayout(next: 'grid' | 'list') {
    setLayout(next)
    localStorage.setItem(layoutKey, next)
  }
  function clearSelection() {
    selection.clear()
    selection.focusCheckbox.current?.focus({preventScroll: true})
  }
  async function downloadSelection() {
    if (downloadPending.current) return
    const nodes = selectedNodes
    if (!nodes.length || nodes.some(node => node.kind === 'folder')) return
    downloadPending.current = true
    setDownloading(true)
    const failed: string[] = []
    try {
      for (const node of nodes) {
        try {
          await downloadResource({kind: 'library', entryId: node.id, name: node.name})
        } catch {
          failed.push(node.name)
        }
      }
      if (failed.length) report(new DisplayError('无法下载：' + failed.join('、')))
    } finally {
      downloadPending.current = false
      setDownloading(false)
    }
  }
  async function restoreFolder(id: string, replace = false, known?: LibraryNode) {
    navigation.current?.abort()
    const controller = new AbortController()
    navigation.current = controller
    setRestoringFolder(Boolean(id))
    try {
      const chain = await libraryTrail(id, controller.signal, known)
      if (!chain.every((node) => node.kind === 'folder' || isPackKind(node.kind))) return
      if (!controller.signal.aborted) {
        setTrail(chain)
        folderURL(chain, replace)
      }
    } catch (e) {
      if (!controller.signal.aborted) {
        setTrail([])
        folderURL([], true)
        report(e)
      }
    } finally {
      if (!controller.signal.aborted) setRestoringFolder(false)
    }
  }
  useEffect(() => {
    const wikiOrigin = originKey ? sessionStorage.getItem(originKey) : ''
    if (originKey) sessionStorage.removeItem(originKey)
    const folder = libraryFileID(initialFolder || new URLSearchParams(location.search).get('folder') || (!initialCategory && wikiOrigin) || '')
    if (folder) void restoreFolder(folder, true)
    const pop = () => void restoreFolder(libraryFileID(new URLSearchParams(location.search).get('folder')) || '', true)
    window.addEventListener('popstate', pop)
    return () => {
      window.removeEventListener('popstate', pop)
      navigation.current?.abort()
      menuRequest.current?.abort()
    }
  }, [initialFolder, initialCategory, originKey])
  function showActions(node: LibraryNode, anchor: HTMLButtonElement) {
    if (rowMenu?.anchor === anchor) {
      setRowMenu(undefined)
      return
    }
    menuRequest.current?.abort()
    const controller = new AbortController()
    menuRequest.current = controller
    setRowMenu({ node, anchor })
    void libraryJSON<ManagedNode>('entry', { id: node.id, actions: '1' }, { signal: controller.signal })
      .then((item) => {
        if (!controller.signal.aborted) setRowMenu((current) => current?.anchor === anchor ? { node: item, anchor } : current)
      })
      .catch((err) => {
        if (!controller.signal.aborted) report(err)
      })
  }
  async function next() {
    const active = request.current
    if (!list?.nextCursor || !active || active.key !== key || active.controller.signal.aborted || active.paging) return
    if (moreButton.current && document.activeElement === moreButton.current) {
      results.current?.querySelector<HTMLButtonElement>('.node-list > li:last-child > .node-item')?.focus({preventScroll: true})
    }
    const { signal } = active.controller
    active.paging = true
    setMoreIssue(undefined)
    setMore(true)
    try {
      const page = await libraryJSON<NodeList>(
        'entries',
        { ...Object.fromEntries(query), cursor: list.nextCursor },
        { signal }
      )
      if (!signal.aborted) setLoaded((current) => {
        if (current?.key !== key) return current
        const ids = new Set(current.entries.map(entry => entry.id))
        return { key, entries: [...current.entries, ...page.entries.filter(entry => !ids.has(entry.id))],
          nextCursor: list.nextCursor === page.nextCursor ? '' : page.nextCursor }
      })
    } catch (reason) {
      if (!signal.aborted) setMoreIssue({key, message: errorMessage(reason)})
    } finally {
      active.paging = false
      if (!signal.aborted) setMore(false)
    }
  }
  function openSpace(route: KnowledgeRoute) {
    if (originKey && parent) sessionStorage.setItem(originKey, parent.id)
    navigate(route)
  }
  function open(node: LibraryNode) {
    if (node.kind === 'space' || node.kind === 'page') {
      openSpace({ spaceId: node.spaceId || node.id, pageId: node.pageId })
    } else if (node.kind === 'folder' || isPackKind(node.kind)) {
      if (node.parentId === (parent?.id || 'root') || node.shareId === node.id) enterFolder([...trail, node])
      else void restoreFolder(node.id, false, node)
      clearFilters()
    } else openLibraryFile(node.id)
  }
  async function submit(form: HTMLFormElement) {
    const data = new FormData(form)
    const name = String(data.get('name') || '').trim()
    if (!name || busy) return
    setBusy(true)
    try {
      if (rename) await libraryJSON('entry', { id: rename.id }, mutation('PATCH', { name }))
      else if (create === 'skill' && parent)
        open(await libraryJSON('skill', { packId: parent.id }, mutation('POST', { name })))
      else await libraryJSON('entry', {}, mutation('POST', { kind: create, name, parentId: parent?.id || 'root' }))
      setCreate('')
      setRename(undefined)
      refresh()
    } catch (reason) {
      report(reason)
    } finally {
      setBusy(false)
    }
  }
  async function uploadFiles(files: File[]) {
    setBusy(true)
    try {
      for (const file of files) {
        if (parent && isPackKind(parent.kind) && /\.zip$/i.test(file.name)) {
          const conflict = await uploadLibraryZip(parent.id, file)
          if (conflict && window.confirm('压缩包内存在同名文件，要覆盖吗？'))
            await uploadLibraryZip(parent.id, file, conflict.revision)
        } else {
          const path = (parent?.path || '').replace(/\/$/, '') + '/' + file.name
          const target =
            parent?.scope === 'sticker_pack'
              ? {
                  kind: 'pack_sticker' as const,
                  entryId: parent.packId || parent.id,
                  path: (parent.relativePath || '').replace(/\/$/, '') + '/' + file.name,
                }
              : parent?.shareId && parent.role !== 'owner'
                ? {
                    kind: 'shared' as const,
                    entryId: parent.shareId || parent.id,
                    path: (parent.relativePath || '').replace(/\/$/, '') + '/' + file.name,
                  }
                : { kind: 'file' as const, path }
          let received: string | undefined
          startUpload({
            file,
            key: JSON.stringify(target),
            run: async ({ signal, onProgress }) => {
              if (received) {
                onProgress('processing')
                const response = await completeResourceUpload(received, undefined, signal)
                if (response.status !== 404) {
                  checkHttpResponse(response)
                  return
                }
                received = undefined
              }
              checkHttpResponse(
                await uploadResource(target, file, {
                  signal,
                  onProgress,
                  onDirectUpload: (id) => {
                    received = id
                  },
                })
              )
            },
            onSuccess: notifyLibraryChanged,
          })
        }
      }
    } catch (reason) {
      report(reason)
    } finally {
      refresh()
      setBusy(false)
    }
  }
  function rowActions(node: ManagedNode, anchor: HTMLButtonElement): SidebarMenuItem[] {
    const action = (run: () => void) => () => {
      setRowMenu(undefined)
      run()
    }
    const items: SidebarMenuItem[] = [{ id: 'open', label: '打开', action: action(() => open(node)) }]
    if (node.canRename && !(node.kind === 'memory' && node.scope === 'index')) {
      items.push({ id: 'rename', label: '重命名', action: action(() => setRename(node)) })
    }
    if (node.canCopy) items.push({ id: 'copy', label: '复制', icon: <Copy />, action: action(() => setRelocate({ mode: 'copy', node })) })
    if (node.canMove) items.push({ id: 'move', label: '移动到', icon: <FolderInput />, action: action(() => setRelocate({ mode: 'move', node })) })
    const shareLabel = libraryShareLabel(node)
    if (shareLabel) items.push({ id: 'share', label: shareLabel, icon: <Share2 />, action: action(() => setSharing(node)) })
    if (node.canDelete) items.push({
      id: 'delete', label: '移到回收站', icon: <Trash2 />, danger: true, separated: true,
      action: action(() => setRemoving(node)),
    })
    if (accountId && node.canRemoveShare) items.push({
      id: 'remove-share', label: '移除共享', icon: <Unlink2 />, danger: true, separated: true,
      action: action(() => {
        anchor.focus({ preventScroll: true })
        setLeavingShare(node)
      }),
    })
    return items
  }
  async function notifications() {
    const result = await libraryJSON<{ entries: Notice[] }>('notifications')
    setNotices(result.entries || [])
    if (result.entries?.some((n) => !n.read))
      checkHttpResponse(await libraryRequest('notifications', {}, mutation('POST', {})))
  }
  const writable = !parent || ['owner', 'editor'].includes(parent.role)
  const createTypes = !parent || (!parent.scope && parent.role === 'owner')
    ? ['folder', 'space', 'skill_pack', 'sticker_pack', 'memory']
    : parent.kind === 'skill_pack' ? ['skill'] : []
  const createItems: SidebarMenuItem[] = [
    ...createTypes.map((id) => ({
      id,
      label: nodeLabels[id],
      icon: <NodeIcon kind={id} />,
      action: () => {
        setToolbarMenu(undefined)
        setCreate(id)
      },
    })),
    {
      id: 'upload',
      label: parent?.kind === 'skill_pack' ? '上传技能 ZIP' : parent?.scope === 'sticker_pack' ? '上传贴纸' : '上传文件',
      icon: <Upload />,
      separated: createTypes.length > 0,
      disabled: busy,
      action: () => {
        setToolbarMenu(undefined)
        upload.current?.click()
      },
    },
  ]
  const filterGroup = (options: [string, string, ReactNode?][], value: string, select: (id: string) => void): SidebarMenuItem[] =>
    options.map(([id, label, icon]) => ({
      id: id || 'all',
      label,
      icon,
      checked: id === value,
      action: () => { select(id); dismissToolbarMenu(true) },
    }))
  const filterItems = filterGroup([['', '全部'], ['mine', '你的条目'], ['shared', '与你共享']], owner, setOwner)
  const filterLinks: SidebarMenuItem[] = [
    { id: 'shared', label: '管理共享', icon: <Share2 aria-hidden="true" />,
      trailingIcon: <ArrowUpRight className="sidebar-menu-trailing" aria-hidden="true" />,
      action: () => { setToolbarMenu(undefined); openShared() } },
    { id: 'favorites', label: '收藏', icon: <Star aria-hidden="true" />,
      trailingIcon: <ArrowUpRight className="sidebar-menu-trailing" aria-hidden="true" />,
      action: () => rootView('favorites') },
    { id: 'trash', label: '回收站', icon: <Trash2 aria-hidden="true" />,
      trailingIcon: <ArrowUpRight className="sidebar-menu-trailing" aria-hidden="true" />,
      action: () => { setToolbarMenu(undefined); trash() } },
  ]
  function toggleMenu(type: NonNullable<typeof toolbarMenu>['type'], anchor: HTMLButtonElement) {
    setToolbarMenu((current) => current?.type === type ? undefined : { type, anchor })
  }
  function dismissToolbarMenu(restoreFocus = false) {
    if (restoreFocus) toolbarMenu?.anchor.focus({preventScroll: true})
    setToolbarMenu(undefined)
  }
  const tabs = [['recommended', '推荐'], ['all', '全部'], ...categories]
  const tab = category || (view !== 'favorites' ? view : '')
  return (
    <section className="node-browser workspace-page" onKeyDown={event => {
      if (!selecting || selection.busy || chat.busy || event.key !== 'Escape' || event.defaultPrevented || event.nativeEvent.isComposing) return
      const target = event.target
      if (!(target instanceof Element) || !event.currentTarget.contains(target) ||
        target.closest('input:not([type="checkbox"]), textarea, [contenteditable], dialog, [role="menu"]')) return
      event.preventDefault()
      clearSelection()
    }}>
      {(parent || view === 'favorites') && <WorkspaceBreadcrumbs items={[
        { id: 'root', label: '资料空间', renderLink: label => <button type="button" onClick={() => rootView('all')}>{label}</button> },
        ...(parent ? trail.map((item, index) => ({
          id: item.id, label: item.name,
          renderLink: (label: ReactNode) => <button type="button" onClick={() => enterFolder(trail.slice(0, index + 1))}>{label}</button>,
        })) : [{ id: 'favorites', label: '收藏' }]),
      ]} />}
      <WorkspacePageHeader heading={<>
        <h1>{parent?.name || (view === 'favorites' ? '收藏' : '资料空间')}</h1>
        {!restoringFolder && !parent && view !== 'favorites' && <LibraryStorageUsage revision={revision} />}
      </>} actions={<>
        <WorkspacePageSearch aria-label="搜索资料空间" value={q} onChange={(e) => setQ(e.target.value)} />
        {writable && (
          <WorkspaceCreateButton aria-haspopup="menu"
            aria-expanded={toolbarMenu?.type === 'create'} onClick={(e) => toggleMenu('create', e.currentTarget)}>
            创建
          </WorkspaceCreateButton>
        )}
        {parent && isPackKind(parent.kind) && (
          <TooltipButton
            className="icon"
            label="下载资源包"
            onClick={() =>
              void downloadPack({
                ...parent,
                entryId: parent.id,
                kind: parent.kind as 'skill_pack' | 'sticker_pack',
              }).catch(report)
            }
          >
            <Download />
          </TooltipButton>
        )}
        <TooltipButton className="icon" label="共享通知" onClick={() => void notifications().catch(report)}>
          <Bell />
        </TooltipButton>
      </>} />
      <input
        ref={upload}
        aria-label="上传文件"
        type="file"
        hidden
        multiple
        accept={parent?.kind === 'skill_pack' ? '.zip' : undefined}
        onChange={(e) => {
          void uploadFiles(Array.from(e.target.files || []))
          e.target.value = ''
        }}
      />
      <div className="node-controls">
        {!parent && (
          <div className="node-tabs" role="group" aria-label="资源分类">
            {tabs.map(([id, label]) => (
              <button type="button" key={id} aria-pressed={tab === id} onClick={() => selectTab(id)}>
                {label}
              </button>
            ))}
          </div>
        )}
        <div className="node-view-tools">
          <TooltipButton className="icon" label="筛选" aria-haspopup="menu"
            aria-expanded={toolbarMenu?.type === 'filter'} data-filtered={!!(owner || source || view === 'favorites') || undefined}
            onClick={(e) => toggleMenu('filter', e.currentTarget)}><ListFilter /></TooltipButton>
          <div className="node-layout-switch" role="group" aria-label="显示方式">
            <TooltipButton className="icon" label="网格视图" aria-pressed={layout === 'grid'}
              onClick={() => changeLayout('grid')}><Grid2X2 /></TooltipButton>
            <TooltipButton className="icon" label="列表视图" aria-pressed={layout === 'list'}
              onClick={() => changeLayout('list')}><List /></TooltipButton>
          </div>
        </div>
      </div>
      {toolbarMenu?.type === 'create' && <SidebarMenu anchor={toolbarMenu.anchor} align="end" label="创建"
        close={() => setToolbarMenu(undefined)} items={createItems} />}
      {toolbarMenu?.type === 'filter' && <SidebarMenu anchor={toolbarMenu.anchor} align="end" label="筛选"
        className="node-filter-menu" clipWithin=".node-browser" close={() => setToolbarMenu(undefined)}
        items={filterItems} groups={[{label: '来源', items: filterGroup(sourceOptions, source, setSource)}]} footerItems={filterLinks} />}
      <div className="node-results" data-layout={layout} ref={results}>
        {firstError ? (
          <p role="alert">
            {firstError}{' '}
            <button className="chip" onClick={refresh}>
              重试
            </button>
          </p>
        ) : !list ? (
          <div role="status" aria-label="正在加载资料">
            <ul className="node-list" data-layout={layout}><NodeSkeletonRows count={6} /></ul>
          </div>
        ) : (
          <>
            {list.entries?.length ? (
              <ul className="node-list" data-layout={layout} data-selecting={selecting || undefined}>
                {list.entries.map((node) => {
                  const mine = node.ownerId === accountId || node.role === 'owner'
                  const sharedFile = !mine && !node.scope
                  const ownerLabel = mine ? '你' : node.ownerName || (sharedFile ? unknownLibraryOwner : '')
                  const title = libraryNodeTitle(node)
                  const canSelect = selectable(node)
                  const selected = canSelect && selection.ids.has(node.id)
                  const togglesSelection = selecting && canSelect
                  return <li key={node.id} data-selected={selected || undefined}>
                    {canSelect && (
                      <label className="library-file-checkbox">
                        <Checkbox
                          aria-label={'选择 ' + title}
                          ref={node.id === focusID ? selection.focusCheckbox : undefined}
                          checked={selected}
                          disabled={selection.busy || chat.busy}
                          onChange={(e) => selection.toggle(node.id, e.target.checked)}
                        />
                      </label>
                    )}
                    <LibraryItemButton node={node} title={title} timezone={timezone}
                      ownerLabel={sharedFile ? ownerLabel : ''} pressed={togglesSelection ? selected : undefined}
                      disabled={togglesSelection && (selection.busy || chat.busy)}
                      onClick={() => togglesSelection ? selection.toggle(node.id) : open(node)} />
                    {ownerLabel && <span className="node-owner" title={ownerLabel}>
                      <span className="avatar" aria-hidden="true">{Array.from(ownerLabel)[0]}</span>
                      <span>{ownerLabel}</span>
                    </span>}
                    <span className="node-row-actions">
                      <TooltipButton className="icon" label={(node.favorite ? '取消收藏 ' : '收藏 ') + title}
                        aria-pressed={node.favorite} onClick={() => {
                          void changeFavorite(node).then(() => {
                            if (view === 'favorites') refresh()
                            else setLoaded((current) => current?.key === key ? {
                              ...current,
                              entries: current.entries.map((entry) => entry.id === node.id ? { ...entry, favorite: !node.favorite } : entry),
                            } : current)
                          }).catch(report)
                        }}><Star fill={node.favorite ? 'currentColor' : 'none'} /></TooltipButton>
                      <TooltipButton className="icon" label={title + ' 的操作'} aria-haspopup="menu"
                        aria-expanded={rowMenu?.node.id === node.id}
                        onClick={(e) => showActions(node, e.currentTarget)}><MoreHorizontal /></TooltipButton>
                    </span>
                  </li>
                })}
                {more && <NodeSkeletonRows count={3} />}
              </ul>
            ) : (
              <div className="node-empty">
                <Folder />
                <p>{q.trim() || category || owner || source ? '没有匹配的条目' : view === 'favorites' ? '暂无收藏' : '暂无条目'}</p>
              </div>
            )}
            {list.nextCursor && <div className="node-continuation">
              {more ? <span role="status" aria-label="正在加载更多资料" /> : <>
                {nextError && <span role="alert">{nextError}</span>}
                <button className="chip" type="button" ref={moreButton} onClick={() => void next()}>{nextError ? '重试' : '加载更多'}</button>
              </>}
              <div ref={sentinel} className="node-list-end" aria-hidden="true" />
            </div>}
          </>
        )}
        {selecting && <FileSelectionActions selection={selection} clear={clearSelection}
          startChat={() => void chat.submit(selectedNodes)} starting={chat.busy} chatOnly={selectedNodes.some(isChatReference)}
          download={() => void downloadSelection()} downloading={downloading}
          move={() => setRelocate({ mode: 'move-selection', nodes: selectedNodes })} />}
      </div>
      {selection.status && <span className="library-file-deletion-status" role="status">{selection.status}</span>}
      {selection.action && <ConfirmAction action={selection.action} close={selection.close} />}
      {create === 'memory' && <CreateMemoryDialog parentId={parent?.id || 'root'} close={() => setCreate('')} created={node => {
        setCreate('')
        open(node)
      }} />}
      {((create && create !== 'memory') || rename) && (
        <Dialog title={rename ? '重命名' : '新建' + nodeLabels[create]} close={() => { setCreate(''); setRename(undefined) }}>
          <form className="work-form" onSubmit={(e) => { e.preventDefault(); void submit(e.currentTarget) }}>
            <label>名称<input autoFocus name="name" required defaultValue={rename?.name || ''} /></label>
            <button className="primary" disabled={busy}>保存</button>
          </form>
        </Dialog>
      )}
      {rowMenu && (
        <SidebarMenu label={libraryNodeTitle(rowMenu.node)} anchor={rowMenu.anchor} align="end" clipWithin=".node-results" close={() => setRowMenu(undefined)}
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
            title: '移到回收站',
            description: '将「' + libraryNodeTitle(removing) + '」移到回收站？',
            label: '移到回收站',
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
      {notices && (
        <Dialog title="共享通知" close={() => setNotices(undefined)}>
          {notices.length ? (
            notices.map((n) => (
              <button
                key={n.id}
                disabled={!n.entryId}
                className="nav-row"
                onClick={() =>
                  void libraryJSON<LibraryNode>('entry', { id: n.entryId })
                    .then((node) => {
                      setNotices(undefined)
                      open(node)
                    })
                    .catch(report)
                }
              >
                {n.title || '共享权限已变更'}
              </button>
            ))
          ) : (
            <p>暂无共享通知</p>
          )}
        </Dialog>
      )}
    </section>
  )
}

function LibraryDestination({
  action,
  close,
  saved,
}: {
  action: Relocation
  close: () => void
  saved: () => void
}) {
  const node = action.mode === 'move-selection' ? undefined : action.node
  const copy = action.mode === 'copy'
  const wiki = node?.kind === 'page'
  const spaceId = node?.spaceId
  const excluded = new Set(action.mode === 'move-selection' ? action.nodes.map(item => item.id) : [action.node.id])
  const [trail, setTrail] = useState<LibraryNode[]>([])
  const folder = trail.at(-1)
  const parentId = folder?.id || 'root'
  const [rows, setRows] = useState<LibraryNode[]>([])
  const [cursor, setCursor] = useState('')
  const [pending, setPending] = useState(true)
  const [busy, setBusy] = useState(false)
  const [loadIssue, setLoadIssue] = useState('')
  const [submitIssue, setSubmitIssue] = useState('')
  const [retry, setRetry] = useState(0)
  const request = useRef<AbortController | undefined>(undefined)
  const submitting = useRef(false)
  const [name, setName] = useState(() => {
    if (action.mode !== 'copy') return ''
    const {kind, name} = action.node
    const ext = kind === 'folder' ? -1 : name.lastIndexOf('.')
    return ext > 0 ? name.slice(0, ext) + ' 副本' + name.slice(ext) : name + ' 副本'
  })
  const invalidDestination = pending || (wiki && !folder) ||
    (action.mode === 'move' && parentId === action.node.parentId) || (copy && !name.trim())
  useEffect(() => {
    const controller = new AbortController()
    if (wiki && spaceId)
      void libraryJSON<LibraryNode>('entry', { spaceId, navigation: '1' }, { signal: controller.signal })
        .then((space) => {
          if (!controller.signal.aborted) setTrail([space])
        })
        .catch((e) => {
          if (!controller.signal.aborted) {
            setLoadIssue(errorMessage(e))
            setPending(false)
          }
        })
    return () => controller.abort()
  }, [wiki, spaceId, retry])
  async function load(after: string, signal: AbortSignal) {
    setPending(true)
    setLoadIssue('')
    try {
      const params: Record<string, string> = { parentId }
      if (!wiki) params.onlyFolders = '1'
      if (action.mode === 'move-selection') params.owner = 'mine'
      if (after) params.cursor = after
      const page = await libraryJSON<NodeList>('entries', params, { signal })
      if (signal.aborted) return
      const options = page.entries.filter(n => !excluded.has(n.id) && (!wiki || n.kind === 'page'))
      setRows((before) => (after ? [...before, ...options] : options))
      setCursor(page.nextCursor || '')
    } catch (e) {
      if (!signal.aborted) setLoadIssue(errorMessage(e))
    } finally {
      if (!signal.aborted) setPending(false)
    }
  }
  useEffect(() => {
    const controller = new AbortController()
    request.current = controller
    setRows([])
    setCursor('')
    if (!wiki || folder) void load('', controller.signal)
    return () => controller.abort()
  }, [wiki, folder?.id, retry])
  function chooseFolder(nextTrail: LibraryNode[]) {
    setSubmitIssue('')
    setTrail(nextTrail)
  }
  async function submit() {
    if (invalidDestination || submitting.current) return
    submitting.current = true
    setBusy(true)
    setSubmitIssue('')
    try {
      if (action.mode === 'move-selection') {
        await libraryJSON('move', {}, mutation('POST', { ids: action.nodes.map(item => item.id), parentId }))
      } else if (action.mode === 'copy') {
        await libraryJSON('entry', { id: action.node.id }, mutation('POST', { action: 'copy', parentId, name: name.trim() }))
      } else {
        await libraryJSON('entry', { id: action.node.id }, mutation('PATCH', { parentId }))
      }
      saved()
    } catch (e) {
      setSubmitIssue(errorMessage(e))
    } finally {
      submitting.current = false
      setBusy(false)
    }
  }
  const title = action.mode === 'move-selection' ? `移动 ${action.nodes.length} 项` :
    (copy ? '复制' : '移动') + '「' + libraryNodeTitle(action.node) + '」'
  return (
    <Dialog title={title} close={close} closeDisabled={busy}>
      <form
        className="work-form"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        <nav aria-label="目标位置" className="node-crumbs">
          {!wiki && (
            <button type="button" disabled={busy} onClick={() => chooseFolder([])}>
              资料空间
            </button>
          )}
          {trail.map((part, i) => (
            <span key={part.id}>
              {(!wiki || i > 0) && <ChevronRight />}
              <button type="button" disabled={busy} onClick={() => chooseFolder(trail.slice(0, i + 1))}>
                {part.name}
              </button>
            </span>
          ))}
        </nav>
        <div className="folder-picker" aria-label="选择目标目录">
          {rows.map((n) => (
            <button type="button" key={n.id} className="nav-row" disabled={busy} onClick={() => chooseFolder([...trail, n])}>
              <NodeIcon kind={n.kind} />
              {n.name}
              <ChevronRight />
            </button>
          ))}
          {pending && <p role="status">正在读取…</p>}
          {cursor && (
            <button
              type="button"
              className="chip"
              disabled={pending || busy}
              onClick={() => {
                if (request.current) void load(cursor, request.current.signal)
              }}
            >
              加载更多
            </button>
          )}
        </div>
        {copy && (
          <label>
            副本名称
            <input name="name" required value={name} disabled={busy} onChange={(e) => setName(e.target.value)} />
          </label>
        )}
        {loadIssue && (
          <p role="alert">
            {loadIssue}{' '}
            <button type="button" className="chip" disabled={busy} onClick={() => setRetry((n) => n + 1)}>
              重新读取目录
            </button>
          </p>
        )}
        {submitIssue && <p role="alert">{submitIssue}</p>}
        <button className="primary" disabled={busy || invalidDestination}>
          {copy ? '复制到此处' : '移动到此处'}
        </button>
      </form>
    </Dialog>
  )
}
