import { useState, type ReactNode } from 'react'
import { CloudDownload, Download, Pencil, Plus, RefreshCw, Send, Settings, Trash2, Upload as UploadIcon } from 'lucide-react'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { reasonMessage } from '../../shared/errors/errors'
import { t } from '../../shared/i18n'
import { formatAccountTime } from '../../shared/lib/account-time'
import { formatBytes } from '../../shared/lib/format-bytes'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { ConfirmAction, Dialog, type ConfirmActionOptions } from '../../shared/ui/dialog'
import { PanelStatus } from '../../shared/ui/forms/panels'
import { SettingsTabPanels, StatusLabel } from '../../shared/ui/forms/settings-components'
import { DataTable, RowActions } from '../../shared/ui/forms/table'
import type { SidebarMenuItem } from '../../shared/ui/sidebar-menu'
import { TooltipButton } from '../../shared/ui/tooltip'
import { AdminEntityButton, type AdminHeading } from '../admin/admin-components'
import { action, download, useContainers } from './api'
import { Distribute, NodeEditor, PoolEditor, PullImage, SettingsEditor, VolumeEditor, type CreatedNode, type EditorProps } from './admin-editors'
import { Assignment } from './assignment'
import { ContainerList } from './container-list'
import { statusLabel } from './details'
import { capacity, type Entity, type Job } from './model'
import { Upload } from './transfer'
import './containers.css'

const sections = ['title', 'pools', 'nodes', 'images', 'artifacts', 'volumes', 'jobs'] as const
type Section = typeof sections[number]
type Editor = (props: EditorProps) => ReactNode
type EntityType = 'Pool' | 'Node' | 'Image' | 'Artifact' | 'Volume'

function jobAction(job: Job) {
  switch (job.action) {
    case 'delete': return t('common.delete')
    case 'export': return t('container.export')
    case 'import': return t('container.restore')
    case 'migrate': return t('container.migrate')
    case 'reimage': return t('container.reimage')
    default: return job.action
  }
}

function Progress({job}: {job: Job}) {
  const phase = job.phase === 'cleanup' ? t('container.cleaning') : job.phase === 'saved' ? t('container.saved') : job.phase
  return <>
    {!!job.total && <>{formatBytes(BigInt(job.bytes ?? 0))} / {formatBytes(BigInt(job.total))}</>}
    {phase && <small>{phase}</small>}
    {!phase && !job.total && '—'}
  </>
}

export function AdminContainers({heading}: {heading: AdminHeading}) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const [active, setActive] = useState<Section>('title')
  const [editor, setEditor] = useState<Editor>()
  const [confirm, setConfirm] = useState<ConfirmActionOptions>()
  const [node, setNode] = useState<CreatedNode>()
  const panel = useContainers(true)
  const state = panel.data
  const refresh = () => void panel.refresh(true)
  const close = () => setEditor(undefined)
  const edit = (show: Editor) => () => setEditor(() => show)
  const tabs = sections.map(id => ({id, label: t(`container.${id}`)}))
  const time = (value: number) => formatAccountTime(value, timezone)
  const name = {id: 'name', label: t('common.name')}
  const pools = {id: 'pools', label: t('container.pools')}
  const nodes = {id: 'nodes', label: t('container.nodes')}

  function actions(item: Entity, kind: EntityType, items: SidebarMenuItem[], removable = true) {
    if (removable) items.push({id: 'delete', label: t('common.delete'), danger: true, icon: <Trash2 />, action: () => setConfirm({
      title: t('common.delete'), description: t('container.removeWarning', {name: item.name}), label: t('common.delete'), danger: true,
      run: async () => {await action(true, 'remove' + kind, item.id); refresh()},
    })})
    return <RowActions label={t('container.actionFor', {name: item.name})} items={items} />
  }
  function editable(item: Entity, kind: EntityType, show: Editor, removable = true) {
    return actions(item, kind, [{id: 'edit', label: t('common.edit'), icon: <Pencil />, action: edit(show)}], removable)
  }
  function get(item: Entity, kind: 'image' | 'artifact'): SidebarMenuItem {
    const name = item.name.replace(/[\\/:]/g, '_')
    const suffix = kind === 'image' ? '.tar' : '.zip'
    const filename = name.endsWith(suffix) ? name : name + suffix
    return {id: 'download', icon: <Download />, label: t('container.download'),
      action: () => void download(true, kind, item.id, filename).catch(report)}
  }
  const create: Partial<Record<Section, [string, Editor]>> = {
    title: [t('container.assign'), props => <Assignment {...props} />],
    pools: [t('container.newPool'), props => <PoolEditor {...props} />],
    nodes: [t('container.newNode'), props => <NodeEditor {...props} created={setNode} />],
    images: [t('container.importImage'), props => <Upload {...props} admin kind="loadImage" />],
    artifacts: [t('container.importArchive'), props => <Upload {...props} admin kind="loadArtifact" />],
    volumes: [t('container.newVolume'), props => <VolumeEditor {...props} />],
  }
  const add = create[active]
  function content() {
    if (!state) return null
    const label = t(`container.${active}`)
    switch (active) {
      case 'title': return <ContainerList admin state={state} refresh={refresh} />
      case 'pools': return <DataTable variant="workspace" label={label} columns={[name, nodes, 'column.actions']}
        rows={Object.values(state.pools).map(pool => {
          const show = (props: EditorProps) => <PoolEditor {...props} pool={pool} />
          return {id: pool.id, cells: [
            <AdminEntityButton label={pool.name} detail={pool.id} onClick={edit(show)} />,
            Object.values(state.nodes).filter(node => node.poolIds?.includes(pool.id)).map(node => node.name).join(' · ') || '—',
            editable(pool, 'Pool', show, pool.id !== 'default'),
          ]}
        })} />
      case 'nodes': return <DataTable variant="workspace" label={label}
        columns={[name, pools, {id: 'capacity', label: t('container.capacity')}, 'column.status', {id: 'seen', label: t('container.lastSeen')}, 'column.actions']}
        rows={Object.values(state.nodes).map(item => {
          const show = (props: EditorProps) => <NodeEditor {...props} node={item} created={setNode} />
          const builtin = item.id === 'builtin'
          return {id: item.id, cells: [
            <AdminEntityButton label={item.name} detail={[item.id, item.platforms?.join(' · ') || t(builtin ? 'container.embedded' : 'container.external')]} onClick={edit(show)} />,
            item.poolIds?.map(id => state.pools[id]?.name || id).join(' · '),
            capacity(item),
            <StatusLabel tone={item.disabled ? 'neutral' : item.online ? 'success' : 'warning'}>{t(item.disabled ? 'admin.disabled' : item.online ? 'container.online' : 'container.offline')}</StatusLabel>,
            time(item.lastSeenAt), editable(item, 'Node', show, !builtin),
          ]}
        })} />
      case 'images': return <DataTable variant="workspace" label={label}
        columns={[name, {id: 'platform', label: t('container.platform')}, 'column.size', {id: 'cached', label: t('container.cached')}, 'column.actions']}
        rows={Object.values(state.images).map(item => ({id: item.id, cells: [
          <>{item.name} {item.id === state.settings.defaultImageId && <StatusLabel>{t('admin.default')}</StatusLabel>}<small>{item.digest}</small></>,
          item.platform, formatBytes(BigInt(item.size)), Object.values(state.nodes).filter(node => node.imageIds?.includes(item.id)).map(node => node.name).join(' · ') || '—',
          actions(item, 'Image', [
            {id: 'distribute', icon: <Send />, label: t('container.distribute'), action: edit(props => <Distribute {...props} image={item} />)},
            get(item, 'image'),
          ]),
        ]}))} />
      case 'artifacts': return <DataTable variant="workspace" label={label}
        columns={[name, 'column.kind', 'column.size', 'column.expiry', 'column.actions']}
        rows={Object.values(state.artifacts).map(item => ({id: item.id, cells: [
          <>{item.name}<small>{item.containerId}</small></>, t(item.kind === 'backup' ? 'container.backup' : 'container.archive'),
          formatBytes(BigInt(item.size)), item.expiresAt ? time(item.expiresAt) : t('container.permanent'),
          actions(item, 'Artifact', [
            {id: 'restore', icon: <UploadIcon />, label: t('container.restore'), action: edit(props => <Assignment {...props} archive={item} />)},
            get(item, 'artifact'),
          ]),
        ]}))} />
      case 'volumes': return <DataTable variant="workspace" label={label}
        columns={[name, nodes, {id: 'mount', label: t('container.mount')}, {id: 'capacity', label: t('container.volumeSize')}, 'column.actions']}
        rows={Object.values(state.volumes).map(item => {
          const show = (props: EditorProps) => <VolumeEditor {...props} volume={item} />
          return {id: item.id, cells: [
            <AdminEntityButton label={item.name} detail={item.retain ? t('container.retain') : undefined} onClick={edit(show)} />,
            state.nodes[item.nodeId]?.name || item.nodeId, item.containerId ? <>{state.containers[item.containerId]?.name || item.containerId}<small>{item.path}</small></> : t('container.unmounted'),
            item.sizeMiB, editable(item, 'Volume', show, !item.containerId),
          ]}
        })} />
      case 'jobs': return <DataTable variant="workspace" label={label}
        columns={['column.action', 'column.target', 'column.status', {id: 'progress', label: t('container.progress')}, 'column.created']}
        rows={Object.values(state.jobs).sort((a, b) => b.createdAt - a.createdAt).map(item => ({id: item.id, cells: [
          <>{jobAction(item)}<small>{item.id}</small></>,
          <>{state.containers[item.target]?.name || item.target}
            <small>{[item.nodeId, item.destination].map(id => id && (state.nodes[id]?.name || id)).filter(Boolean).join(' → ')}</small>
          </>,
          <>{statusLabel(item.state)}{item.error && <small>{reasonMessage(item.error) ?? item.error}</small>}</>,
          <Progress job={item} />, time(item.createdAt),
        ]}))} />
    }
  }
  return <>
    {heading(<>
      {active === 'images' && <TooltipButton className="chip" label={t('container.pull')} disabled={!state}
        onClick={edit(props => <PullImage {...props} />)}><CloudDownload /><span>{t('container.pull')}</span></TooltipButton>}
      {add && <TooltipButton className="primary" label={add[0]} disabled={!state} onClick={edit(add[1])}>
        <Plus /><span>{add[0]}</span>
      </TooltipButton>}
      <TooltipButton className="icon" label={t('common.refresh')} onClick={refresh}><RefreshCw /></TooltipButton>
      <TooltipButton className="icon" label={t('container.settings')} disabled={!state}
        onClick={edit(props => <SettingsEditor {...props} />)}><Settings /></TooltipButton>
    </>)}
    <SettingsTabPanels label={t('container.title')} tabs={tabs} active={active} select={setActive}>
      <PanelStatus {...panel} />
      {content()}
    </SettingsTabPanels>
    {state && editor?.({state, close, refresh})}
    {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
    {node && <Dialog title={t('container.token')} description={t('container.tokenNotice')} close={() => setNode(undefined)}>
      <dl className="log-fields"><dt>{t('container.nodeID')}</dt><dd>{node.id}</dd><dt>{t('container.token')}</dt><dd>{node.token}</dd></dl>
    </Dialog>}
  </>
}
