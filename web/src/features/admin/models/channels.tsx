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
      <button type="button" className="primary" onClick={() => setEdit('new')}><PlusIcon aria-hidden="true" />新建模型渠道</button>
    </>)}
    <PanelStatus {...panel} />
    {panel.data && <DataTable variant="workspace" label="模型渠道列表" columns={['渠道','状态','上游协议','可用模型','密钥','操作']}
      rows={panel.data.channels.map(channel=>({id:channel.id,cells:[
      <AdminEntityButton label={channel.name} detail={channel.endpoint} onClick={() => setEdit(channel)} />,
      <StatusLabel tone={channel.enabled ? 'success' : 'warning'}>{channel.enabled ? '已启用' : '已停用'}</StatusLabel>,
      <AdminText>{channel.protocols.map(p=>protocols.find(([id])=>id===p)?.[1]??p).join('、')}</AdminText>,
      <AdminText>{channel.models.join('、')}</AdminText>,channel.keys.filter(key=>key.enabled).length,
      <RowActions label={`${channel.name}的操作`} items={[
        {id: 'edit', label: '编辑', icon: <EditIcon aria-hidden="true" />, action: () => setEdit(channel)},
        {id: 'delete', label: '删除', icon: <TrashIcon aria-hidden="true" />, danger: true, separated: true,
          action: () => setRemove(channel)},
      ]} />,
    ]}))} />}
    {edit && <ChannelEditor key={edit==='new'?'new':edit.id} value={edit==='new'?undefined:edit} close={()=>setEdit(undefined)} refresh={panel.refresh} />}
    {remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: '删除模型渠道', label: '删除渠道', danger: true,
      description: <p>删除「{remove.name}」并移除相关候选上游？没有其他候选的模型将停用。</p>,
      run: async () => {
        await api.deleteModelChannel({id: remove.id})
        await panel.refresh()
      },
    }} />}
  </>
}
