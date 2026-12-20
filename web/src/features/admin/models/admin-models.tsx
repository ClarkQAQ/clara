import { useState } from 'react'
import type { ManagedModel } from '../../../rpc/cloud/v1/models_pb'
import { api } from '../../../shared/api/api'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { ConfirmAction } from '../../../shared/ui/dialog'
import { AsyncSelect } from '../../../shared/ui/dropdown'
import { DataTable, RowActions } from '../../../shared/ui/forms/table'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { StatusLabel } from '../../../shared/ui/forms/settings-components'
import { EditIcon, PlusIcon, TrashIcon } from '../../../shared/ui/openai-icons'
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
      <small><AdminText>{[model.activeTarget?.channelName||active.channelName,model.activeTarget?.keyName].filter(Boolean).join(' · ') || '当前上游不可用'}</AdminText></small>
    </span>
    <AsyncSelect compact label={'切换 '+(model.displayName||model.id)+' 的当前上游'} placeholder="切换当前上游"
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
  const [edit,setEdit]=useState<ManagedModel|'new'>()
  const [remove,setRemove]=useState<ManagedModel>()
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button type="button" className="primary" disabled={!panel.data} onClick={() => setEdit('new')}><PlusIcon aria-hidden="true" />新建模型</button>
    </>)}
    <PanelStatus {...panel} />
    {panel.data && <DataTable variant="workspace" label="模型列表" columns={['模型','可见性','当前上游','切换方式','价格','操作']} rows={panel.data.models.map(model=>{
      const cycleCount = model.price?.weeklySchedule?.rules.length ?? 0
      const name = model.displayName || model.id
      return {id:model.id,cells:[
        <AdminEntityButton label={name} detail={model.id} onClick={() => setEdit(model)} />,
        <StatusLabel>{[model.apiEnabled ? 'API' : '', model.internalEnabled ? '应用内' : '', model.subscriptionOnly && (model.apiEnabled || model.internalEnabled) ? '需要订阅档位' : ''].filter(Boolean).join('、') || '隐藏'}</StatusLabel>,
        <ActiveUpstream model={model} refresh={panel.refresh} />,model.automatic?'故障自动切换':'手动',
        model.price ? <div className="model-price-summary">
          <AdminText>{model.price.name || '默认价格'}</AdminText>
          <small>{model.price.input} / {model.price.output} {model.price.currency}</small>
          <small>每百万输入 / 输出 token</small>
          {cycleCount > 0 && <small>{cycleCount} 个计价区间</small>}
        </div> : '—',
        <RowActions label={`${name}的操作`} items={[
          {id: 'edit', label: '编辑', icon: <EditIcon aria-hidden="true" />, action: () => setEdit(model)},
          {id: 'delete', label: '删除', icon: <TrashIcon aria-hidden="true" />, danger: true, separated: true,
            action: () => setRemove(model)},
        ]} />,
      ]}
    })} />}
    {edit && panel.data && <ModelEditor defaults={panel.data.defaultLimits} value={edit==='new'?undefined:edit} currency={panel.data.billingCurrency} close={()=>setEdit(undefined)} refresh={panel.refresh} />}
    {remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: '删除模型', label: '删除模型', danger: true,
      description: <p>删除 {remove.displayName || remove.id}？引用此模型的客户端需要重新选择。</p>,
      run: async () => {
        await api.deleteManagedModel({id: remove.id})
        await panel.refresh()
      },
    }} />}
  </>
}
