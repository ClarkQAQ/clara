import { t } from '../../../../web/src/shared/i18n'
import { showTransfers } from '../uploads/upload-task-store'
import type { useLibraryNavigation } from './use-library-navigation'
import { useRef, useState, type ReactNode } from 'react'
import {
  ArrowDownUp, ArrowUpRight, Bell, Grid2X2, List, ListFilter, Plus, Share2, Star, Trash2, Upload,
  WandSparkles,
} from 'lucide-react'
import { NodeIcon } from './library-node-icon'
import { libraryRequest } from '../../../../web/src/shared/api/transfers'
import { checkHttpResponse } from '../../../../web/src/shared/errors/errors'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { categories, sortOptions } from './library-filters'
import { SidebarMenu, type SidebarMenuItem } from '../../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { libraryJSON, mutation, nodeLabels, type LibraryNode } from '../library-nodes'
import { LibraryName } from '../library-name'
import {
  WorkspaceBreadcrumbs, WorkspaceCreateButton, WorkspacePageHeader, WorkspacePageSearch,
} from '../../../../web/src/shared/ui/workspace-page'
import { LibraryStorageUsage } from '../storage-usage'

type Notice = { id: string; title: string; createdAt: number; entryId: string; read: boolean }
const sourceOptions = (): [string, string, ReactNode?][] => [
  ['', t('library.sources')],
  ['created', t('library.created'), <Plus aria-hidden="true" />],
  ['uploaded', t('library.uploaded'), <Upload aria-hidden="true" />],
  ['generated', t('library.generatedFiles'), <WandSparkles aria-hidden="true" />],
]

export function LibraryToolbar({navigation, revision, writable, uploadFiles, setCreate, openShared, trash}: {
  navigation: ReturnType<typeof useLibraryNavigation>
  revision: number
  writable: boolean
  uploadFiles: (files: File[]) => void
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
  const createTypes = ['folder', 'page', 'skill', 'memory']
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
      label: t('library.uploadFile'),
      icon: <Upload />,
      separated: createTypes.length > 0,
      action: () => {
        setToolbarMenu(undefined)
        upload.current?.click()
      },
    },
  ]
  const filterGroup = <T extends string>(options: readonly (readonly [T, string, ReactNode?])[], value: T, select: (id: T) => void): SidebarMenuItem[] =>
    options.map(([id, label, icon]) => ({
      id: id || 'all',
      label,
      icon,
      checked: id === value,
      action: () => { select(id); dismissToolbarMenu(true) },
    }))
  const filterItems = filterGroup([['', t('common.all')], ['mine', t('library.owned')], ['shared', t('library.sharedWithYou')]], owner, setOwner)
  const filterLinks: SidebarMenuItem[] = [
    { id: 'shared', label: t('library.manageSharing'), icon: <Share2 aria-hidden="true" />,
      trailingIcon: <ArrowUpRight className="sidebar-menu-trailing" aria-hidden="true" />,
      action: () => { setToolbarMenu(undefined); openShared() } },
    { id: 'favorites', label: t('library.favorites'), icon: <Star aria-hidden="true" />,
      trailingIcon: <ArrowUpRight className="sidebar-menu-trailing" aria-hidden="true" />,
      action: () => showRoot('favorites') },
    { id: 'trash', label: t('library.trash'), icon: <Trash2 aria-hidden="true" />,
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
      { id: 'root', label: t('app.library'), renderLink: label => <button type="button" onClick={() => showRoot('all')}>{label}</button> },
      ...(parent ? trail.map((item, index) => ({
        id: item.id, label: item.name,
        renderLink: (label: ReactNode) => <button type="button" onClick={() => enterFolder(trail.slice(0, index + 1))}>{label}</button>,
      })) : [{ id: 'favorites', label: t('library.favorites') }]),
    ]} />}
    <WorkspacePageHeader heading={<>
      <h1>{parent ? <LibraryName name={parent.name} sharing={parent.sharing} /> : favorites ? t('library.favorites') : t('app.library')}</h1>
      {!restoringFolder && !parent && !favorites && <LibraryStorageUsage revision={revision} />}
    </>} actions={<>
      <WorkspacePageSearch aria-label={t('library.search')} value={q} onChange={(e) => setQ(e.target.value)} />
      {writable && (
        <WorkspaceCreateButton aria-haspopup="menu"
          aria-expanded={toolbarMenu?.type === 'create'} onClick={(e) => toggleMenu('create', e.currentTarget)}>{t('common.create')}</WorkspaceCreateButton>
      )}
      <TooltipButton className="icon" label={t('library.transfers')} onClick={showTransfers}><ArrowDownUp /></TooltipButton>
      <TooltipButton className="icon" label={t('library.notifications')} onClick={() => void notifications().catch(report)}>
        <Bell />
      </TooltipButton>
    </>} />
    <input
      ref={upload}
      aria-label={t('library.uploadFile')}
      type="file"
      hidden
      multiple
      onChange={(e) => {
        uploadFiles(Array.from(e.target.files || []))
        e.target.value = ''
      }}
    />
    <div className="node-controls">
      <div className="node-tabs" role="group" aria-label={t('library.category')}>
        {categories().map(([id, label]) => (
          <button type="button" key={id} aria-pressed={!favorites && category === id} onClick={() => selectTab(id)}>
            {label}
          </button>
        ))}
      </div>
      <div className="node-view-tools">
        <TooltipButton className="icon" label={t('library.filter')} aria-haspopup="menu"
          aria-expanded={toolbarMenu?.type === 'filter'} data-filtered={!!(owner || source || favorites) || undefined}
          onClick={(e) => toggleMenu('filter', e.currentTarget)}><ListFilter /></TooltipButton>
        <div className="node-layout-switch" role="group" aria-label={t('library.view')}>
          <TooltipButton className="icon" label={t('library.grid')} aria-pressed={layout === 'grid'}
            onClick={() => changeLayout('grid')}><Grid2X2 /></TooltipButton>
          <TooltipButton className="icon" label={t('library.list')} aria-pressed={layout === 'list'}
            onClick={() => changeLayout('list')}><List /></TooltipButton>
        </div>
      </div>
    </div>
    {toolbarMenu?.type === 'create' && <SidebarMenu anchor={toolbarMenu.anchor} align="end" label={t('common.create')}
      close={() => setToolbarMenu(undefined)} items={createItems} />}
    {toolbarMenu?.type === 'filter' && <SidebarMenu anchor={toolbarMenu.anchor} align="end" label={t('library.filter')}
      className="node-filter-menu" clipWithin=".node-browser" close={() => setToolbarMenu(undefined)}
      items={filterItems} groups={[
        {label: t('library.source'), items: filterGroup(sourceOptions(), source, setSource)},
        {label: t('library.sort'), items: filterGroup(sortOptions(), sort, setSort)},
      ]} footerItems={filterLinks} />}
    {notices && (
      <Dialog title={t('library.notifications')} close={() => setNotices(undefined)}>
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
              {n.title || t('library.permissionsChanged')}
            </button>
          ))
        ) : (
          <p>{t('library.noNotifications')}</p>
        )}
      </Dialog>
    )}
  </>
}
