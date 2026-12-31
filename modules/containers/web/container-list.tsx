import { lazy, Suspense, useState } from 'react'
import { Archive, ArrowLeftRight, Box, FileText, Folder, Info, Layers, Pencil, Play, RotateCw, Settings, Square, Terminal, Trash2 } from 'lucide-react'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { t } from '../../../web/src/shared/i18n'
import { ConfirmAction, type ConfirmActionOptions } from '../../../web/src/shared/ui/dialog'
import { EditDialog } from '../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../web/src/shared/ui/forms/form-data'
import { SettingRow, SettingsGroup } from '../../../web/src/shared/ui/forms/settings-components'
import { DataTable, RowActions } from '../../../web/src/shared/ui/forms/table'
import type { SidebarMenuItem } from '../../../web/src/shared/ui/sidebar-menu'
import { AdminEntityButton } from '@clara/admin/web/admin-components'
import { action } from './api'
import { Assignment } from './assignment'
import { ContainerAccount, ContainerStatus, Details, Resources, Retention } from './details'
import { Files } from './files'
import { Logs } from './logs'
import { readOnly, type Container, type State } from './model'
import { imageNames, names } from './policy-fields'

const ContainerTerminal = lazy(() => import('./terminal'))
type View = 'details' | 'preferences' | 'update' | 'files' | 'terminal' | 'logs' | 'migrate' | 'reimage'

export function ContainerList({state, admin, refresh}: {state: State; admin: boolean; refresh: () => void}) {
  const report = useErrorReporter()
  const [dialog, show] = useState<{id: string; view: View} | undefined>(() => {
    const id = new URLSearchParams(location.search).get('container')
    if (id && !admin) return {id, view: 'details'}
  })
  const [confirm, setConfirm] = useState<ConfirmActionOptions>()
  const [pending, setPending] = useState('')
  const items = Object.values(state.containers ?? {}).sort((a, b) => a.createdAt - b.createdAt)
  const selected = dialog && state.containers?.[dialog.id]
  const close = () => show(undefined)

  function controls(item: Container) {
    const {id, name} = item
    const active = item.grant === 'active'
    const bound = !!item.nodeId
    const running = item.status === 'running'
    const blocked = pending === id || item.grant === 'deleting'
    const open = (view: View) => () => show({view, id})
    const run = async (op: string) => {
      setPending(id)
      try {
        await action(admin, op, id)
      } finally {
        setPending('')
        refresh()
      }
    }
    const confirmRun = (op: string, label: string, remove = false) => () => setConfirm({
      title: label, label, danger: remove, description: t(remove ? 'container.deleteWarning' : op === 'export' ? 'container.exportStop' : 'container.interruptWarning', {name}),
      run: () => run(op),
    })
    const actions: SidebarMenuItem[] = [
      {id: 'details', icon: <Info />, label: t('container.details'), action: open('details')},
      {id: 'files', icon: <Folder />, label: t('container.files'), disabled: blocked || !bound, action: open('files')},
      {id: 'terminal', icon: <Terminal />, label: t('container.terminal'), disabled: blocked || readOnly(item) || !bound, action: open('terminal')},
      {id: 'logs', icon: <FileText />, label: t('container.logs'), disabled: blocked || !bound, action: open('logs')},
    ]
    if (active) {
      if (!running && item.desired !== 'running') actions.push({
        id: 'start', label: t('container.start'), icon: <Play />, separated: true, disabled: blocked, action: () => void run('start').catch(report),
      })
      if (item.desired === 'running' || !readOnly(item)) actions.push({
        id: 'stop', label: t('container.stop'), icon: <Square />, separated: running, disabled: blocked,
        action: confirmRun('stop', t('container.stop')),
      })
      if (running && !readOnly(item)) actions.push({
        id: 'restart', label: t('container.restart'), icon: <RotateCw />, disabled: blocked,
        action: confirmRun('restart', t('container.restart')),
      })
      actions.push({id: 'preferences', label: t(item.source === 'manual' ? 'common.rename' : 'container.preferences'),
        icon: <Pencil />, action: open('preferences'), disabled: blocked})
    }
    if (admin) {
      if (item.source === 'manual') actions.push({
        id: 'update', icon: <Settings />, label: t('container.update'), separated: true, action: open('update'), disabled: blocked,
      })
      actions.push(
        {id: 'migrate', icon: <ArrowLeftRight />, label: t('container.migrate'), action: open('migrate'),
          disabled: blocked || !bound || !active || !!item.targetNodeId},
        {id: 'reimage', icon: <Layers />, label: t('container.reimage'), action: open('reimage'), disabled: blocked || !bound || !active},
        {id: 'export', icon: <Archive />, label: t('container.export'), disabled: blocked || !bound, action: running ? confirmRun('export', t('container.export')) : () => void run('export').catch(report)},
        {id: 'delete', icon: <Trash2 />, label: t('common.delete'), danger: true, disabled: blocked,
          action: confirmRun('delete', t('common.delete'), true)},
      )
    }
    return <RowActions label={t('container.actionFor', {name})} items={actions} />
  }

  const details = (item: Container) => () => show({id: item.id, view: 'details'})
  return <>
    {admin ? <DataTable variant="workspace" label={t('container.title')}
      columns={[{id: 'name', label: t('common.name')}, 'column.account', {id: 'capacity', label: t('container.capacity')},
        'column.status', 'column.expiry', 'column.actions']}
      rows={items.map(item => ({id: item.id, cells: [
        <AdminEntityButton label={item.name} detail={state.nodes[item.nodeId]?.name || item.id} onClick={details(item)} />,
        <><ContainerAccount item={item} state={state} /><small>{t(item.source === 'manual' ? 'container.manual' : 'container.subscription')}</small></>,
        <Resources item={item} />, <ContainerStatus item={item} />, <Retention item={item} />, controls(item),
      ]}))} /> :
      <SettingsGroup className="container-list">
        {!items.length && <p className="connection-empty">{t('shared.empty')}</p>}
        {items.map(item => <SettingRow key={item.id} className="connection-row" label={
          <button className="connection-row-button" type="button" aria-label={item.name} onClick={details(item)}>
            <span className="connection-icon" aria-hidden="true"><Box /></span>
            <span className="connection-name">{item.name}<small><Resources item={item} />
              {item.grant === 'retained' && <span>{t('container.cleanup')} · <Retention item={item} /></span>}
            </small></span>
          </button>
        }>
          <ContainerStatus item={item} />{controls(item)}
        </SettingRow>)}
      </SettingsGroup>}
    {dialog && !selected && <p className="subtle" role="status">{t('container.missing')}</p>}
    {selected && dialog && <ContainerDialog key={selected.id} {...{admin, state, refresh, close}} item={selected} view={dialog.view} />}
    {confirm && <ConfirmAction action={confirm} close={() => setConfirm(undefined)} />}
  </>
}

function ContainerDialog({admin, state, refresh, close, item, view}: {
  admin: boolean; state: State; refresh: () => void; close: () => void; item: Container; view: View
}) {
  const {id} = item
  const props = {admin, item, close}
  if (view === 'details') return <Details {...props} state={state} />
  if (view === 'files') return <Files {...props} />
  if (view === 'terminal') return readOnly(item) ? <Details {...props} state={state} /> :
    <Suspense fallback={<p role="status">{t('common.loading')}</p>}><ContainerTerminal {...props} /></Suspense>
  if (view === 'logs') return <Logs {...props} />
  if (view === 'update') return <Assignment {...props} state={state} refresh={refresh} />
  if (view === 'preferences') return <EditDialog title={item.name} close={close} save={async form => {
    await action(admin, view, id, {name: field(form, 'name'), priority: Number(field(form, 'priority'))})
    refresh()
  }}>
    <label>{t('common.name')}<input name="name" required defaultValue={item.name} /></label>
    {item.source === 'subscription' && <label>{t('container.keepPriority')}
      <input name="priority" type="number" required step={1} defaultValue={item.priority} />
      <small>{t('container.priorityHint')}</small>
    </label>}
  </EditDialog>
  const migrate = view === 'migrate'
  const options = Object.entries(migrate ? names(state.nodes) : imageNames(state)).filter(([key]) => key !== (migrate ? item.nodeId : item.imageId))
  const title = t(migrate ? 'container.migrate' : 'container.reimage')
  return <EditDialog title={title} submit={title} close={close} save={async form => {
    await action(true, view, id, {[migrate ? 'nodeId' : 'imageId']: field(form, 'target')})
    refresh()
  }}>
    <label>{t(migrate ? 'container.destination' : 'container.image')}<select name="target" required defaultValue="">
      <option value="" disabled>{t('container.targetRequired')}</option>
      {options.map(([key, name]) => <option key={key} value={key}>{name}</option>)}
    </select></label>
    <p>{t(migrate ? 'container.migrateWarning' : 'container.reimageWarning')}</p>
  </EditDialog>
}
