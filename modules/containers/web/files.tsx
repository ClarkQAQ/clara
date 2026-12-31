import { useState } from 'react'
import { ArrowUp, Copy, Download, File, Folder, FolderPlus, FolderSymlink, Pencil, Trash2, Upload as UploadIcon } from 'lucide-react'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { t } from '../../../web/src/shared/i18n'
import { formatAccountTime } from '../../../web/src/shared/lib/account-time'
import { formatBytes } from '../../../web/src/shared/lib/format-bytes'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { ConfirmAction, Dialog } from '../../../web/src/shared/ui/dialog'
import { EditDialog } from '../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../web/src/shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../web/src/shared/ui/forms/panels'
import { StatusLabel } from '../../../web/src/shared/ui/forms/settings-components'
import { DataTable, RowActions } from '../../../web/src/shared/ui/forms/table'
import type { SidebarMenuItem } from '../../../web/src/shared/ui/sidebar-menu'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import { action, download } from './api'
import { readOnly, type Container } from './model'
import { Upload } from './transfer'
import { WorkspaceTransfer } from './workspace-transfer'

type Entry = {name: string; size: number; dir: boolean; modified: number}
type Operation = {kind: 'remove' | 'rename'; entry: Entry} | {kind: 'mkdir'} | {kind: 'upload'}
  | {kind: 'copy' | 'move'; entry?: Entry}

export function Files({item, admin, close}: {item: Container; admin: boolean; close: () => void}) {
  const {id} = item
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const [directory, open] = useState('/')
  const [edit, setEdit] = useState<Operation>()
  const panel = usePanel(async signal => {
    const {entries} = await action<{entries: Entry[]}>(admin, 'files', id, {path: directory}, signal)
    return {directory, entries: (entries ?? []).sort((a, b) => Number(b.dir) - Number(a.dir) || a.name.localeCompare(b.name))}
  }, directory)
  const prefix = directory === '/' ? '/' : directory + '/'
  const entries = panel.data?.directory === directory ? panel.data.entries : undefined
  const locked = readOnly(item)
  const refresh = () => void panel.refresh(true)
  const dismiss = () => setEdit(undefined)

  function actions(entry: Entry) {
    const options: SidebarMenuItem[] = []
    if (!entry.dir) options.push({id: 'download', icon: <Download />, label: t('container.download'),
      action: () => void download(admin, 'download', id, entry.name, prefix + entry.name).catch(report)})
    options.push({id: 'copy', icon: <Copy />, label: t('common.copy'), action: () => setEdit({kind: 'copy', entry})})
    if (!locked) options.push(
      {id: 'move', icon: <FolderSymlink />, label: t('container.move'), action: () => setEdit({kind: 'move', entry})},
      {id: 'rename', icon: <Pencil />, label: t('common.rename'), action: () => setEdit({kind: 'rename', entry})},
      {id: 'remove', icon: <Trash2 />, label: t('common.delete'), danger: true, action: () => setEdit({kind: 'remove', entry})},
    )
    return <RowActions label={t('container.actionFor', {name: entry.name})} items={options} />
  }
  return <Dialog title={item.name + ' · ' + t('container.files')} close={close} className="container-files">
    <div className="container-file-bar">
      <TooltipButton className="icon" label={t('container.parent')} disabled={directory === '/'}
        onClick={() => open(directory.slice(0, directory.lastIndexOf('/')) || '/')}><ArrowUp /></TooltipButton>
      <code>{prefix}</code>
      {locked ? <StatusLabel>{t('container.readonly')}</StatusLabel> : <>
        <TooltipButton className="icon" label={t('container.mkdir')} onClick={() => setEdit({kind: 'mkdir'})}><FolderPlus /></TooltipButton>
        <TooltipButton className="icon" label={t('container.copyInto')} onClick={() => setEdit({kind: 'copy'})}><Copy /></TooltipButton>
        <TooltipButton className="icon" label={t('container.moveInto')} onClick={() => setEdit({kind: 'move'})}><FolderSymlink /></TooltipButton>
        <TooltipButton className="icon" label={t('container.upload')} onClick={() => setEdit({kind: 'upload'})}><UploadIcon /></TooltipButton>
      </>}
    </div>
    <PanelStatus {...panel} />
    {entries && <DataTable label={t('container.files')} variant="workspace"
      columns={[{id: 'name', label: t('common.name')}, 'column.size', 'column.modified', 'column.actions']}
      rows={entries.map(entry => ({id: entry.name, cells: [
        entry.dir ? <button className="workspace-table-primary container-file" onClick={() => open(prefix + entry.name)}><Folder />{entry.name}</button> :
          <span className="container-file"><File />{entry.name}</span>,
        entry.dir ? '—' : formatBytes(BigInt(entry.size)), formatAccountTime(entry.modified, timezone), actions(entry),
      ]}))} />}
    {edit && (edit.kind === 'copy' || edit.kind === 'move') && (!locked || edit.kind === 'copy' && edit.entry) &&
      <WorkspaceTransfer {...{admin, id, prefix, locked, refresh}} kind={edit.kind} name={edit.entry?.name} close={dismiss} />}
    {!locked && edit?.kind === 'upload' && <Upload admin={admin} id={id} kind="upload" directory={prefix} refresh={refresh} close={dismiss} />}
    {!locked && edit?.kind === 'remove' && <ConfirmAction close={dismiss} action={{
      label: t('common.delete'), title: t('common.delete'), danger: true,
      description: t('container.removeWarning', {name: edit.entry.name}),
      run: async () => {await action(admin, 'remove', id, {path: prefix + edit.entry.name}); refresh()},
    }} />}
    {!locked && edit && (edit.kind === 'mkdir' || edit.kind === 'rename') && <EditDialog
      title={t(edit.kind === 'mkdir' ? 'container.mkdir' : 'common.rename')} close={dismiss} save={async form => {
        const path = prefix + field(form, 'name')
        await action(admin, edit.kind, id, edit.kind === 'rename' ? {path: prefix + edit.entry.name, to: path} : {path})
        refresh()
      }}>
      <label>{t('common.name')}<input name="name" required defaultValue={edit.kind === 'rename' ? edit.entry.name : ''} /></label>
    </EditDialog>}
  </Dialog>
}
