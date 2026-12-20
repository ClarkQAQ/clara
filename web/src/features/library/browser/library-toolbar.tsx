import { importFiles, showArchives } from '../uploads/archives'
import type { useLibraryNavigation } from './use-library-navigation'
import { useLibraryUpload } from './use-library-upload'
import { useRef, useState, type ReactNode } from 'react'
import {
  ArrowUpRight, Bell, Download, Grid2X2, List, ListFilter, Plus, Share2, Star, Trash2, Upload,
  WandSparkles,
} from 'lucide-react'
import { NodeIcon } from './library-node-icon'
import { libraryRequest } from '../../../shared/api/transfers'
import { checkHttpResponse } from '../../../shared/errors/errors'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { Dialog } from '../../../shared/ui/dialog'
import { categories, sortOptions } from './library-filters'
import { SidebarMenu, type SidebarMenuItem } from '../../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { libraryJSON, mutation, nodeLabels, type LibraryNode } from '../library-nodes'
import {
  WorkspaceBreadcrumbs, WorkspaceCreateButton, WorkspacePageHeader, WorkspacePageSearch,
} from '../../../shared/ui/workspace-page'
import { LibraryStorageUsage } from '../storage-usage'

type Notice = { id: string; title: string; createdAt: number; entryId: string; read: boolean }
const sourceOptions: [string, string, ReactNode?][] = [
  ['', '所有来源'],
  ['created', '已创建', <Plus aria-hidden="true" />],
  ['uploaded', '已上传', <Upload aria-hidden="true" />],
  ['generated', '生成的文件', <WandSparkles aria-hidden="true" />],
]

export function LibraryToolbar({navigation, revision, busy, setBusy, refresh, setCreate, openShared, trash}: {
  navigation: ReturnType<typeof useLibraryNavigation>
  revision: number
  busy: boolean
  setBusy: (busy: boolean) => void
  refresh: () => void
  setCreate: (kind: string) => void
  openShared: () => void
  trash: () => void
}) {
  const {
    parent, trail, restoringFolder, rootView, enterFolder, open,
    q, setQ, owner, setOwner, source, setSource, favorites, category, selectTab, layout, changeLayout, sort, setSort,
  } = navigation
  const report = useErrorReporter()
  const [notices, setNotices] = useState<Notice[]>()
  const [toolbarMenu, setToolbarMenu] = useState<{ type: 'create' | 'filter'; anchor: HTMLButtonElement }>()
  const upload = useRef<HTMLInputElement>(null)
  const uploadFiles = useLibraryUpload(parent, setBusy, refresh)

  function showRoot(view: 'all' | 'favorites') {
    rootView(view)
    dismissToolbarMenu(true)
  }

  async function notifications() {
    const result = await libraryJSON<{ entries: Notice[] }>('notifications')
    setNotices(result.entries || [])
    if (result.entries?.some((n) => !n.read))
      checkHttpResponse(await libraryRequest('notifications', {}, mutation('POST', {})))
  }
  const writable = !parent || ['owner', 'editor'].includes(parent.role)
  const createTypes = ['folder', 'page', 'skill', 'memory']
  const special = useRef<HTMLInputElement>(null)
  const uploadType = useRef<'skill' | 'import'>('import')
  function chooseFile(type: typeof uploadType.current) {
    setToolbarMenu(undefined)
    const input = special.current!
    uploadType.current = type
    input.accept = '.zip'
    input.click()
  }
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
      label: '上传文件',
      icon: <Upload />,
      separated: createTypes.length > 0,
      disabled: busy,
      action: () => {
        setToolbarMenu(undefined)
        upload.current?.click()
      },
    },
    {id:'skill-import',label:'导入技能 ZIP',icon:<NodeIcon kind="skill" />,action:() => chooseFile('skill')},
    {id:'extract',label:'解压到此处',icon:<NodeIcon kind="archive" />,action:() => chooseFile('import')},
  ]
  const filterGroup = <T extends string>(options: readonly (readonly [T, string, ReactNode?])[], value: T, select: (id: T) => void): SidebarMenuItem[] =>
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
      action: () => showRoot('favorites') },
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
  return <>
    {(parent || favorites) && <WorkspaceBreadcrumbs items={[
      { id: 'root', label: '资料空间', renderLink: label => <button type="button" onClick={() => showRoot('all')}>{label}</button> },
      ...(parent ? trail.map((item, index) => ({
        id: item.id, label: item.name,
        renderLink: (label: ReactNode) => <button type="button" onClick={() => enterFolder(trail.slice(0, index + 1))}>{label}</button>,
      })) : [{ id: 'favorites', label: '收藏' }]),
    ]} />}
    <WorkspacePageHeader heading={<>
      <h1>{parent?.name || (favorites ? '收藏' : '资料空间')}</h1>
      {!restoringFolder && !parent && !favorites && <LibraryStorageUsage revision={revision} />}
    </>} actions={<>
      <WorkspacePageSearch aria-label="搜索资料空间" value={q} onChange={(e) => setQ(e.target.value)} />
      {writable && (
        <WorkspaceCreateButton aria-haspopup="menu"
          aria-expanded={toolbarMenu?.type === 'create'} onClick={(e) => toggleMenu('create', e.currentTarget)}>
          创建
        </WorkspaceCreateButton>
      )}
      <TooltipButton className="icon" label="ZIP 任务" onClick={showArchives}><Download /></TooltipButton>
      <TooltipButton className="icon" label="共享通知" onClick={() => void notifications().catch(report)}>
        <Bell />
      </TooltipButton>
    </>} />
    <input ref={special} type="file" hidden onChange={e => {
      const files = Array.from(e.target.files || [])
      e.target.value = ''
      void importFiles(files, parent?.id || 'root', uploadType.current).then(refresh).catch(report)
    }} />
    <input
      ref={upload}
      aria-label="上传文件"
      type="file"
      hidden
      multiple
      onChange={(e) => {
        void uploadFiles(Array.from(e.target.files || []))
        e.target.value = ''
      }}
    />
    <div className="node-controls">
      <div className="node-tabs" role="group" aria-label="资源分类">
        {categories.map(([id, label]) => (
          <button type="button" key={id} aria-pressed={!favorites && category === id} onClick={() => selectTab(id)}>
            {label}
          </button>
        ))}
      </div>
      <div className="node-view-tools">
        <TooltipButton className="icon" label="筛选" aria-haspopup="menu"
          aria-expanded={toolbarMenu?.type === 'filter'} data-filtered={!!(owner || source || favorites) || undefined}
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
      items={filterItems} groups={[
        {label: '来源', items: filterGroup(sourceOptions, source, setSource)},
        {label: '排序方式', items: filterGroup(sortOptions, sort, setSort)},
      ]} footerItems={filterLinks} />}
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
  </>
}
