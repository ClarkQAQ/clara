import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import type { ManagedModel } from '../../../../web/src/rpc/cloud/v1/models_pb'
import { api } from '../../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { AsyncSelect } from '../../../../web/src/shared/ui/dropdown'
import { DataTable, RowActions } from '../../../../web/src/shared/ui/forms/table'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { EditIcon, PlusIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { AdminEntityButton, AdminRefreshButton, AdminText, type AdminHeading } from '../admin-components'
import { ModelEditor } from './model-editor'
import { routingOptions } from './routing-options'

function ActiveUpstream({model,refresh}: {model:ManagedModel;refresh:()=>Promise<void>}) {
  const [busy,setBusy]=useState(false)
  const report = useErrorReporter()
  const active=model.candidates[model.active]
  if(!active) return '—'
  return <div className="active-upstream">
    <span>
      <AdminText>{active.upstreamModel}</AdminText>
      <small><AdminText>{[model.activeTarget?.channelName||active.channelName,model.activeTarget?.keyName].filter(Boolean).join(' · ') || t('admin.model.upstreamUnavailable')}</AdminText></small>
    </span>
    <AsyncSelect compact label={t('admin.model.switchFor', {name: model.displayName || model.id})} placeholder={t('admin.model.switch')}
      disabled={busy} selected={model.activeTarget} sourceKey={model.id+':'+model.revision} load={routingOptions('targets',model.id)} change={option=>{
        if(option.candidate===undefined)return
        setBusy(true)
        void api.switchManagedModelUpstream({modelId:model.id,candidate:option.candidate,keyId:option.keyId,revision:model.revision})
          .then(refresh).catch(reason=>{report(reason);void refresh()}).finally(()=>setBusy(false))
      }} />
  </div>
}

export function Models({heading}: {heading: AdminHeading}) {
  const panel=usePanel(signal=>api.listManagedModels({}, {signal}))
  usePageChange('models', () => void panel.refresh(true))
  const [edit,setEdit]=useState<ManagedModel|'new'>()
  const [remove,setRemove]=useState<ManagedModel>()
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button type="button" className="primary" disabled={!panel.data} onClick={() => setEdit('new')}><PlusIcon aria-hidden="true" />{t('admin.model.new')}</button>
    </>)}
    <PanelStatus {...panel} />
    {panel.data && <DataTable variant="workspace" label={t('admin.model.list')} columns={['column.model','column.visibility','column.upstream','column.switching','column.price','column.actions']} rows={panel.data.models.map(model=>{
      const cycleCount = model.price?.weeklySchedule?.rules.length ?? 0
      const name = model.displayName || model.id
      return {id:model.id,cells:[
        <AdminEntityButton label={name} detail={model.id} onClick={() => setEdit(model)} />,
        <StatusLabel>{[model.apiEnabled ? 'API' : '', model.internalEnabled ? t('admin.model.inApp') : '', model.subscriptionOnly && (model.apiEnabled || model.internalEnabled) ? t('admin.model.subscriptionRequired') : ''].filter(Boolean).join(t('shared.listSeparator')) || t('admin.model.hidden')}</StatusLabel>,
        <ActiveUpstream model={model} refresh={panel.refresh} />,model.automatic?t('admin.model.failover'):t('admin.model.manual'),
        model.price ? <div className="model-price-summary">
          <AdminText>{model.price.name || t('admin.pricing.default')}</AdminText>
          <small>{model.price.input} / {model.price.output} {model.price.currency}</small>
          <small>{t('admin.model.pricing')}</small>
          {cycleCount > 0 && <small>{t('admin.model.periods', {count: cycleCount})}</small>}
        </div> : '—',
        <RowActions label={t('admin.actions', {name})} items={[
          {id: 'edit', label: t('common.edit'), icon: <EditIcon aria-hidden="true" />, action: () => setEdit(model)},
          {id: 'delete', label: t('common.delete'), icon: <TrashIcon aria-hidden="true" />, danger: true, separated: true,
            action: () => setRemove(model)},
        ]} />,
      ]}
    })} />}
    {edit && panel.data && <ModelEditor defaults={panel.data.defaultLimits} value={edit==='new'?undefined:edit} currency={panel.data.billingCurrency} close={()=>setEdit(undefined)} refresh={panel.refresh} />}
    {remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: t('admin.model.delete'), label: t('admin.model.delete'), danger: true,
      description: <p>{t('admin.model.confirmDelete', {name: remove.displayName || remove.id})}</p>,
      run: async () => {
        await api.deleteManagedModel({id: remove.id})
        await panel.refresh()
      },
    }} />}
  </>
}
