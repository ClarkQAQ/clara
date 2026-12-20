import { ArrowDown } from 'lucide-react'
import { useState } from 'react'
import type { ManagedModel, ModelCandidate } from '../../../rpc/cloud/v1/models_pb'
import { api } from '../../../shared/api/api'
import { DisplayError } from '../../../shared/errors/errors'
import { AsyncSelect } from '../../../shared/ui/dropdown'
import { ChipSelect, Switch } from '../../../shared/ui/form-controls'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field } from '../../../shared/ui/forms/form-data'
import { SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { ArrowUpIcon, PlusIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { defaultEffortLabel, effortOrder } from '../../chat/composer/models/reasoning'
import { ModelPriceEditor } from '../billing/admin-model-pricing'
import { createModelPriceDraft, modelPriceInput } from '../billing/admin-model-pricing-values'
import { ProcessingLimits, scopeOverrides } from './processing-limits'
import { routingOptions, rowID } from './routing-options'

const modalityOptions=[['text','文本'],['image','图片'],['audio','音频'],['file','文件'],['video','视频']].map(([value,label])=>({value,label}))

type Candidate = Pick<ModelCandidate,'channelId'|'upstreamModel'|'keyId'|'channelName'|'keyName'>

export function ModelEditor({value,defaults,currency,close,refresh}: {value?:ManagedModel;defaults:Record<string,bigint>;currency:string;close:()=>void;refresh:()=>Promise<void>}) {
  const [candidates,setCandidates]=useState(()=>value?.candidates.map(item=>({channelId:item.channelId,upstreamModel:item.upstreamModel,keyId:item.keyId,channelName:item.channelName,keyName:item.keyName,row:rowID()}))??[])
  const [originalActive]=useState(()=>candidates[value?.active??0])
  const [pricing,setPricing]=useState(()=>createModelPriceDraft(value?.price))
  const [modalities,setModalities]=useState(value?.modalities??['text','image'])
  const [levels,setLevels]=useState(()=>{
    const saved=value?.reasoningLevels.length?value.reasoningLevels:value?.reasoningEfforts.map(level=>({level,displayName:''}))??[]
    return saved.map(({level,displayName})=>({level,displayName,row:rowID()}))
  })
  const [reasoning,setReasoning]=useState(levels.length>0)
  const available=effortOrder.filter(level=>!levels.some(row=>row.level===level))
  function addLevel() {
    const level=available[0]
    if(level)setLevels(items=>[...items,{level,displayName:'',row:rowID()}])
  }
  function move(index:number,offset:number) {
    setCandidates(list=>{
      const next=list.slice()
      const item=next.splice(index,1)[0]
      next.splice(index+offset,0,item)
      return next
    })
  }
  function update(row:string,change:Partial<Candidate>) {
    setCandidates(list=>list.map(item=>item.row===row?{...item,...change}:item))
  }
  return <EditDialog className="model-editor" title={value?'编辑模型':'新建模型'} close={close} save={async data=>{
    if (!modalities.length) throw new DisplayError('至少选择一种输入模态')
    if(candidates.some(item=>!item.channelId || !item.upstreamModel)) throw new DisplayError('请为每个候选选择渠道和模型')
    const active=Math.max(0,candidates.findIndex(item=>item.row===originalActive?.row))
    const target=candidates[active]
    const same=target?.channelId===originalActive?.channelId && target?.upstreamModel===originalActive?.upstreamModel && target?.keyId===originalActive?.keyId
    await api.putManagedModel({model:{
      id:field(data,'id'),displayName:field(data,'displayName'),apiEnabled:data.has('api'),internalEnabled:data.has('internal'),subscriptionOnly:data.has('subscriptionOnly'),
      contextWindow:BigInt(field(data,'context')||'0'),maxOutputTokens:BigInt(field(data,'outputLimit')||'0'),
      modalities,reasoningLevels:reasoning?levels.map(({level,displayName})=>({level,displayName})):[],
      automatic:field(data,'mode')==='automatic',active,activeKeyId:same?value?.activeKeyId:target?.keyId,revision:value?.revision??0n,
      candidates:candidates.map(({channelId,upstreamModel,keyId})=>({channelId,upstreamModel,keyId})),
      price:modelPriceInput(pricing),
      limitOverrides:scopeOverrides(data,'model'),
    }})
    await refresh()
  }}>
    <SettingsGroup className="config-section admin-form-group" title="基本信息" headingLevel="h3">
      <div className="config-grid">
        <label>模型 API ID<input name="id" defaultValue={value?.id} readOnly={!!value} maxLength={120} required /></label>
        <label>显示名称<input name="displayName" defaultValue={value?.displayName} maxLength={120} /></label>
        <label>上下文窗口（token）<input name="context" type="number" min="1" defaultValue={value?.contextWindow?String(value.contextWindow):undefined} /></label>
        <label>最大输出（可选）<input name="outputLimit" type="number" min="1" defaultValue={value?.maxOutputTokens?String(value.maxOutputTokens):undefined} /></label>
      </div>
      <div className="config-grid">
        <Switch label="对 API 可用" name="api" defaultChecked={value?.apiEnabled??true} />
        <Switch label="在应用内可用" name="internal" defaultChecked={value?.internalEnabled??true} />
        <Switch label="需要订阅档位" name="subscriptionOnly" defaultChecked={value?.subscriptionOnly??false} />
      </div>
      <ChipSelect label="输入模态" options={modalityOptions} value={modalities} change={setModalities} />
    </SettingsGroup>
    <ProcessingLimits scope="model" defaults={defaults} overrides={value?.limitOverrides} />
    <SettingsGroup className="config-section admin-form-group" title="推理强度" headingLevel="h3"
      actions={<Switch label="启用推理强度" checked={reasoning} onChange={event=>setReasoning(event.target.checked)} />}>
      {reasoning && <>
        {levels.length>0 && <div className="reasoning-mapping mapping-labels"><span>固定档位</span><span>显示名称</span></div>}
        {levels.map(item=><div className="reasoning-mapping" key={item.row}>
          <select aria-label="推理档位" value={item.level} onChange={event=>{
            const level=event.target.value
            setLevels(items=>items.map(row=>row.row===item.row?{...row,level}:row))
          }}>{effortOrder.filter(level=>level===item.level||available.includes(level)).map(level=>
            <option value={level} key={level}>{level}</option>)}</select>
          <input aria-label={item.level+' 档位显示名称'} value={item.displayName} maxLength={128} placeholder={defaultEffortLabel(item.level)}
            onChange={event=>setLevels(items=>items.map(row=>row.row===item.row?{...row,displayName:event.target.value}:row))} />
          <button type="button" className="icon danger" aria-label={'移除 '+item.level+' 档位'}
            onClick={()=>setLevels(items=>items.filter(row=>row.row!==item.row))}><TrashIcon /></button>
        </div>)}
        <button type="button" className="chip" disabled={!available.length} onClick={addLevel}><PlusIcon />添加档位</button>
      </>}
    </SettingsGroup>
    <SettingsGroup className="config-section admin-form-group" title="候选上游" headingLevel="h3">
      <label>切换方式<select name="mode" defaultValue={value?.automatic?'automatic':'manual'}><option value="manual">手动固定</option><option value="automatic">故障自动切换</option></select></label>
      <div className="upstream-candidates">
        {candidates.map((item,index)=><div className="upstream-candidate" key={item.row}>
            <AsyncSelect label={'渠道 '+(index+1)} placeholder="选择渠道" sourceKey="channels" load={routingOptions('channels')}
              selected={item.channelId?{value:item.channelId,label:item.channelName||item.channelId}:undefined}
              change={option=>{
                if(option.value!==item.channelId)update(item.row,{channelId:option.value,channelName:option.label,upstreamModel:'',keyId:'',keyName:''})
              }} />
            <AsyncSelect label={'上游模型 '+(index+1)} placeholder="选择模型" sourceKey={item.channelId} load={routingOptions('models',item.channelId)}
              disabled={!item.channelId} selected={item.upstreamModel?{value:item.upstreamModel,label:item.upstreamModel}:undefined}
              change={option=>update(item.row,{upstreamModel:option.value})} />
            <AsyncSelect label={'密钥 '+(index+1)} placeholder="全部启用密钥" sourceKey={item.channelId} load={routingOptions('keys',item.channelId)}
              disabled={!item.channelId} selected={{value:item.keyId,label:item.keyName||item.keyId||'全部启用密钥'}}
              change={option=>update(item.row,{keyId:option.value,keyName:option.label})} />
            <div className="credential-actions">
              <button type="button" className="icon" title="上移" aria-label="上移候选" disabled={index===0} onClick={()=>move(index,-1)}><ArrowUpIcon /></button>
              <button type="button" className="icon" title="下移" aria-label="下移候选" disabled={index===candidates.length-1} onClick={()=>move(index,1)}><ArrowDown /></button>
              <button type="button" className="icon danger" title="移除" aria-label="移除候选" onClick={()=>setCandidates(list=>list.filter(value=>value.row!==item.row))}><TrashIcon /></button>
            </div>
          </div>)}
        <button type="button" className="chip" onClick={()=>setCandidates(items=>[...items,{row:rowID(),channelId:'',channelName:'',upstreamModel:'',keyId:'',keyName:''}])}><PlusIcon />添加候选</button>
      </div>
    </SettingsGroup>
    <ModelPriceEditor currency={currency} draft={pricing} change={setPricing} />
  </EditDialog>
}
