import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import type { ModelChannel } from '../../../../web/src/rpc/cloud/v1/models_pb'
import { api } from '../../../../web/src/shared/api/api'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { DataTable, RowActions } from '../../../../web/src/shared/ui/forms/table'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { EditIcon, PlusIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { AdminEntityButton, AdminRefreshButton, AdminText, type AdminHeading } from '../admin-components'
import { needsCodexLogin } from './admin-channel-values'
import { ChannelEditor, protocols } from './channel-editor'
import { codexKind } from './codex-login'

export function Channels({heading}: {heading: AdminHeading}) {
  const panel=usePanel(signal=>api.listModelChannels({}, {signal}))
  usePageChange('models', () => void panel.refresh(true))
  const [edit,setEdit]=useState<ModelChannel|'new'>()
  const [remove,setRemove]=useState<ModelChannel>()
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button type="button" className="primary" onClick={() => setEdit('new')}><PlusIcon aria-hidden="true" />{t('admin.channel.new')}</button>
    </>)}
    <PanelStatus {...panel} />
    {panel.data && <DataTable variant="workspace" label={t('admin.channel.list')} columns={['column.channel','column.status','column.protocol','column.models','column.keys','column.actions']}
      rows={panel.data.channels.map(channel => {
        const codex = channel.kind === codexKind
        const available = channel.keys.filter(key => key.enabled && (!codex || !needsCodexLogin(key))).length
        const unavailable = codex && !available
        const status = !channel.enabled ? t('admin.disabled') : unavailable ? t('admin.unavailable') : t('admin.enabled')
        return {id: channel.id, cells: [
          <AdminEntityButton label={channel.name} detail={codex ? t('admin.codex.subscription') : channel.endpoint} onClick={() => setEdit(channel)} />,
          <StatusLabel tone={channel.enabled && !unavailable ? 'success' : 'warning'}>{status}</StatusLabel>,
          <AdminText>{channel.protocols.map(p=>protocols.find(([id])=>id===p)?.[1]??p).join(t('shared.listSeparator'))}</AdminText>,
          <AdminText>{channel.models.join(t('shared.listSeparator'))}</AdminText>,
          <>{available}{codex && channel.keys.some(needsCodexLogin) && <small>{t('admin.codex.required')}</small>}</>,
          <RowActions label={t('admin.actions', {name: channel.name})} items={[
            {id: 'edit', label: t('common.edit'), icon: <EditIcon aria-hidden="true" />, action: () => setEdit(channel)},
            {id: 'delete', label: t('common.delete'), icon: <TrashIcon aria-hidden="true" />, danger: true, separated: true,
              action: () => setRemove(channel)},
          ]} />,
        ]}
      })} />}
    {edit && panel.data && <ChannelEditor defaults={panel.data.defaultLimits} key={edit==='new'?'new':edit.id} value={edit==='new'?undefined:edit} close={()=>setEdit(undefined)} refresh={panel.refresh} />}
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
