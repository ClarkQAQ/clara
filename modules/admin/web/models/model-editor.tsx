import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { ArrowDown } from 'lucide-react'
import { useRef, useState, type RefObject } from 'react'
import type { ManagedModel, ModelCandidate } from '../../../../web/src/rpc/cloud/v1/models_pb'
import { api } from '../../../../web/src/shared/api/api'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { AsyncSelect } from '../../../../web/src/shared/ui/dropdown'
import { ChipSelect, RoundedTextarea, Switch } from '../../../../web/src/shared/ui/form-controls'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { ArrowUpIcon, PlusIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { defaultEffortLabel, effortOrder } from '@clara/chat/web/composer/models/reasoning'
import { ModelPriceEditor } from '../billing/admin-model-pricing'
import { createModelPriceDraft, modelPriceInput } from '../billing/admin-model-pricing-values'
import { ModelSection } from './model-section'
import { ProcessingLimits, scopeOverrides } from './processing-limits'
import { routingOptions, rowID } from './routing-options'

const modalityOptions = () => [['text',t('admin.model.text')],['image',t('admin.model.image')],['audio',t('admin.model.audio')],['file',t('admin.model.file')],['video',t('admin.model.video')]].map(([value,label])=>({value,label}))

type Candidate = Pick<ModelCandidate,'channelId'|'upstreamModel'|'keyId'|'channelName'|'keyName'>

function readSection<T>(ref: RefObject<HTMLDivElement | null>, read: () => T): T {
  try {
    return read()
  } catch (error) {
    const section = ref.current?.closest('details')
    if (section) {
      section.open = true
      section.querySelector('summary')?.focus()
    }
    throw error
  }
}

export function ModelEditor({value,defaults,currency,close,refresh}: {value?:ManagedModel;defaults:Record<string,bigint>;currency:string;close:()=>void;refresh:()=>Promise<void>}) {
  const limitsSection = useRef<HTMLDivElement>(null)
  const candidatesSection = useRef<HTMLDivElement>(null)
  const priceSection = useRef<HTMLDivElement>(null)
  const recurringSection = useRef<HTMLDivElement>(null)
  const [candidates,setCandidates]=useState(()=>value?.candidates.map(item=>({channelId:item.channelId,upstreamModel:item.upstreamModel,keyId:item.keyId,channelName:item.channelName,keyName:item.keyName,row:rowID()}))??[])
  const [originalActive]=useState(()=>candidates[value?.active??0])
  const providers = usePanel(signal => api.listModelChannels({}, {signal}))
  usePageChange('models', () => void providers.refresh(true))
  const active = Math.max(0, candidates.findIndex(item => item.row === originalActive?.row))
  const channel = providers.data?.channels.find(item => item.id === candidates[active]?.channelId)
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
  return <EditDialog className="model-editor managed-model-editor" title={value?t('admin.model.edit'):t('admin.model.new')} close={close} save={async data=>{
    if (!modalities.length) throw new DisplayError(() => t('admin.model.selectInput'))
    readSection(candidatesSection, () => {
      if(candidates.some(item=>!item.channelId || !item.upstreamModel)) throw new DisplayError(() => t('admin.model.selectUpstream'))
    })
    const target=candidates[active]
    const same=target?.channelId===originalActive?.channelId && target?.upstreamModel===originalActive?.upstreamModel && target?.keyId===originalActive?.keyId
    await api.putManagedModel({model:{
      id:field(data,'id'),displayName:field(data,'displayName'),apiEnabled:data.has('api'),internalEnabled:data.has('internal'),subscriptionOnly:data.has('subscriptionOnly'),
      contextWindow:BigInt(field(data,'context')||'0'),maxOutputTokens:BigInt(field(data,'outputLimit')||'0'),
      allRequestsPrompt: String(data.get('allRequestsPrompt') ?? ''),
      agentPrompt: String(data.get('agentPrompt') ?? ''),
      modalities,reasoningLevels:reasoning?levels.map(({level,displayName})=>({level,displayName})):[],
      automatic:field(data,'mode')==='automatic',active,activeKeyId:same?value?.activeKeyId:target?.keyId,revision:value?.revision??0n,
      candidates:candidates.map(({channelId,upstreamModel,keyId})=>({channelId,upstreamModel,keyId})),
      price: readSection(pricing.name.trim() ? recurringSection : priceSection, () => modelPriceInput(pricing)),
      limitOverrides: providers.data ? readSection(limitsSection, () => scopeOverrides(data, 'model')) : value?.limitOverrides,
    }})
    await refresh()
  }}>
    <SettingsGroup className="config-section admin-form-group" title={t('admin.model.basics')} headingLevel="h3">
      <div className="config-grid">
        <label>{t('admin.model.apiId')}<input name="id" defaultValue={value?.id} readOnly={!!value} maxLength={120} required /></label>
        <label>{t('admin.account.displayName')}<input name="displayName" defaultValue={value?.displayName} maxLength={120} /></label>
        <label>{t('admin.model.context')}<input name="context" type="number" min="1" defaultValue={value?.contextWindow?String(value.contextWindow):undefined} /></label>
        <label>{t('admin.model.maxOutput')}<input name="outputLimit" type="number" min="1" defaultValue={value?.maxOutputTokens?String(value.maxOutputTokens):undefined} /></label>
      </div>
      <div className="config-grid">
        <Switch label={t('admin.model.apiAccess')} name="api" defaultChecked={value?.apiEnabled??true} />
        <Switch label={t('admin.model.appAccess')} name="internal" defaultChecked={value?.internalEnabled??true} />
        <Switch label={t('admin.model.subscriptionRequired')} name="subscriptionOnly" defaultChecked={value?.subscriptionOnly??false} />
      </div>
      <ChipSelect label={t('admin.model.modalities')} options={modalityOptions()} value={modalities} change={setModalities} />
    </SettingsGroup>
    <ModelSection title={t('admin.model.prompts')}>
      <label>{t('admin.model.allRequestsPrompt')}
        <RoundedTextarea name="allRequestsPrompt" rows={3} defaultValue={value?.allRequestsPrompt} />
      </label>
      <label>{t('admin.model.agentPrompt')}
        <RoundedTextarea name="agentPrompt" rows={3} defaultValue={value?.agentPrompt} />
      </label>
    </ModelSection>
    {providers.data
      ? <ProcessingLimits scope="model" ref={limitsSection} defaults={{
        ...defaults, ...channel?.limitOverrides,
        upstream_idle_timeout: channel?.limitOverrides.upstream_idle_timeout || channel?.limitOverrides.upstream_header_timeout || defaults.upstream_idle_timeout,
      }} overrides={value?.limitOverrides} />
      : <PanelStatus busy={providers.busy} error={providers.error} refresh={() => void providers.refresh()} />}
    <ModelSection title={t('admin.model.effort')}>
      <Switch label={t('admin.model.enableEffort')} checked={reasoning} onChange={event=>setReasoning(event.target.checked)} />
      {reasoning && <>
        {levels.length>0 && <div className="reasoning-mapping mapping-labels"><span>{t('admin.model.fixed')}</span><span>{t('admin.account.displayName')}</span></div>}
        {levels.map(item=><div className="reasoning-mapping" key={item.row}>
          <select aria-label={t('admin.model.levels')} value={item.level} onChange={event=>{
            const level=event.target.value
            setLevels(items=>items.map(row=>row.row===item.row?{...row,level}:row))
          }}>{effortOrder.filter(level=>level===item.level||available.includes(level)).map(level=>
            <option value={level} key={level}>{level}</option>)}</select>
          <input aria-label={t('admin.model.levelLabel', {name: item.level})} value={item.displayName} maxLength={128} placeholder={defaultEffortLabel(item.level)}
            onChange={event=>setLevels(items=>items.map(row=>row.row===item.row?{...row,displayName:event.target.value}:row))} />
          <button type="button" className="icon danger" aria-label={t('admin.model.removeLevel', {name: item.level})}
            onClick={()=>setLevels(items=>items.filter(row=>row.row!==item.row))}><TrashIcon /></button>
        </div>)}
        <button type="button" className="chip" disabled={!available.length} onClick={addLevel}><PlusIcon />{t('admin.plan.addTier')}</button>
      </>}
    </ModelSection>
    <ModelSection title={t('admin.model.candidates')} ref={candidatesSection}>
      <label>{t('admin.model.routing')}<select name="mode" defaultValue={value?.automatic?'automatic':'manual'}><option value="manual">{t('admin.model.pin')}</option><option value="automatic">{t('admin.model.failover')}</option></select></label>
      <div className="upstream-candidates">
        {candidates.map((item,index)=><div className="upstream-candidate" key={item.row}>
            <AsyncSelect label={t('admin.model.channel', {index: index + 1})} placeholder={t('admin.model.chooseChannel')} sourceKey="channels" load={routingOptions('channels')}
              selected={item.channelId?{value:item.channelId,label:item.channelName||item.channelId}:undefined}
              change={option=>{
                if(option.value!==item.channelId)update(item.row,{channelId:option.value,channelName:option.label,upstreamModel:'',keyId:'',keyName:''})
              }} />
            <AsyncSelect label={t('admin.model.upstream', {index: index + 1})} placeholder={t('admin.model.chooseModel')} sourceKey={item.channelId} load={routingOptions('models',item.channelId)}
              disabled={!item.channelId} selected={item.upstreamModel?{value:item.upstreamModel,label:item.upstreamModel}:undefined}
              change={option=>update(item.row,{upstreamModel:option.value})} />
            <AsyncSelect label={t('admin.model.key', {index: index + 1})} placeholder={t('admin.model.allKeys')} sourceKey={item.channelId} load={routingOptions('keys',item.channelId)}
              disabled={!item.channelId} selected={{value:item.keyId,label:item.keyName||item.keyId||t('admin.model.allKeys')}}
              change={option=>update(item.row,{keyId:option.value,keyName:option.label})} />
            <div className="credential-actions">
              <button type="button" className="icon" title={t('admin.model.moveUp')} aria-label={t('admin.model.candidateUp')} disabled={index===0} onClick={()=>move(index,-1)}><ArrowUpIcon /></button>
              <button type="button" className="icon" title={t('admin.model.moveDown')} aria-label={t('admin.model.candidateDown')} disabled={index===candidates.length-1} onClick={()=>move(index,1)}><ArrowDown /></button>
              <button type="button" className="icon danger" title={t('admin.remove')} aria-label={t('admin.model.removeCandidate')} onClick={()=>setCandidates(list=>list.filter(value=>value.row!==item.row))}><TrashIcon /></button>
            </div>
          </div>)}
        <button type="button" className="chip" onClick={()=>setCandidates(items=>[...items,{row:rowID(),channelId:'',channelName:'',upstreamModel:'',keyId:'',keyName:''}])}><PlusIcon />{t('admin.model.addCandidate')}</button>
      </div>
    </ModelSection>
    <ModelPriceEditor currency={currency} draft={pricing} change={setPricing} priceRef={priceSection} recurringRef={recurringSection} />
  </EditDialog>
}
