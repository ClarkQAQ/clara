import { t } from '../../../shared/i18n'
import { useState } from 'react'
import type { ModelChannel } from '../../../rpc/cloud/v1/models_pb'
import { api } from '../../../shared/api/api'
import { ConfirmAction } from '../../../shared/ui/dialog'
import { DataTable, RowActions } from '../../../shared/ui/forms/table'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { StatusLabel } from '../../../shared/ui/forms/settings-components'
import { EditIcon, PlusIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { AdminEntityButton, AdminRefreshButton, AdminText, type AdminHeading } from '../admin-components'
import { ChannelEditor, protocols } from './channel-editor'

export function Channels({heading}: {heading: AdminHeading}) {
  const panel=usePanel(signal=>api.listModelChannels({}, {signal}))
  const [edit,setEdit]=useState<ModelChannel|'new'>()
  const [remove,setRemove]=useState<ModelChannel>()
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button type="button" className="primary" onClick={() => setEdit('new')}><PlusIcon aria-hidden="true" />{t('admin.channel.new')}</button>
    </>)}
    <PanelStatus {...panel} />
    {panel.data && <DataTable variant="workspace" label={t('admin.channel.list')} columns={['column.channel','column.status','column.protocol','column.models','column.keys','column.actions']}
      rows={panel.data.channels.map(channel=>({id:channel.id,cells:[
      <AdminEntityButton label={channel.name} detail={channel.endpoint} onClick={() => setEdit(channel)} />,
      <StatusLabel tone={channel.enabled ? 'success' : 'warning'}>{channel.enabled ? t('admin.enabled') : t('admin.disabled')}</StatusLabel>,
      <AdminText>{channel.protocols.map(p=>protocols.find(([id])=>id===p)?.[1]??p).join(t('shared.listSeparator'))}</AdminText>,
      <AdminText>{channel.models.join(t('shared.listSeparator'))}</AdminText>,channel.keys.filter(key=>key.enabled).length,
      <RowActions label={t('admin.actions', {name: channel.name})} items={[
        {id: 'edit', label: t('common.edit'), icon: <EditIcon aria-hidden="true" />, action: () => setEdit(channel)},
        {id: 'delete', label: t('common.delete'), icon: <TrashIcon aria-hidden="true" />, danger: true, separated: true,
          action: () => setRemove(channel)},
      ]} />,
    ]}))} />}
    {edit && <ChannelEditor key={edit==='new'?'new':edit.id} value={edit==='new'?undefined:edit} close={()=>setEdit(undefined)} refresh={panel.refresh} />}
    {remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: t('admin.channel.deleteModel'), label: t('admin.channel.delete'), danger: true,
      description: <p>{t('admin.channel.confirmDelete', {name: remove.name})}</p>,
      run: async () => {
        await api.deleteModelChannel({id: remove.id})
        await panel.refresh()
      },
    }} />}
  </>
}
