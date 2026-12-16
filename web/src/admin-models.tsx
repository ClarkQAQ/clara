import { useEffect, useRef, useState } from 'react'
import { ArrowDown } from 'lucide-react'
import { api } from './api'
import { AdminEntityButton, AdminRefreshButton, AdminText, type AdminHeading } from './admin-components'
import { ConfirmAction, Dialog } from './dialog'
import { Checkbox } from './checkbox'
import { TooltipButton } from './tooltip'
import { channelCredentials, channelModels, selectModels } from './admin-channel-values'
import { useErrorReporter } from './error-provider'
import { DisplayError, isFormError } from './errors'
import { ModelPriceEditor } from './admin-model-pricing'
import { createModelPriceDraft, modelPriceInput } from './admin-model-pricing-values'
import { ChipSelect, RoundedTextarea, Switch } from './form-controls'
import { AsyncSelect, type LoadOptions } from './dropdown'
import { CredentialLine, type CredentialDraft } from './credential-line'
import { ArrowUpIcon, DownloadIcon, EditIcon, PlusIcon, TrashIcon } from './openai-icons'
import { defaultEffortLabel, effortOrder } from './reasoning'
import { DataTable, EditDialog, field, message, Pager, PanelStatus, RowActions, usePanel } from './panels'
import type { DiscoverChannelModelsResponse, ManagedModel, ModelCandidate, ModelChannel, RoutingOption } from './rpc/cloud/v1/models_pb'
import { SettingsDisclosure, SettingsGroup, StatusLabel } from './settings-components'

const protocols=[['responses','Responses'],['completions','Chat Completions']] as const
const protocolOptions=protocols.map(([value,label])=>({value,label}))
const modalityOptions=[['text','文本'],['image','图片'],['audio','音频'],['file','文件'],['video','视频']].map(([value,label])=>({value,label}))
let rowSequence=0
const rowID=()=>String(++rowSequence)
const pageSize=30
const channelModelLimit = 500
function routingOptions(kind:string,id='',excluded:string[]=[]):LoadOptions {
  return async (search,offset,signal)=>{
    const result = await api.listRoutingOptions({kind,id,search,offset,limit:pageSize,excluded},{signal})
    return {...result, options:result.options.map(option=>({...option,label:routingOptionLabel(option)}))}
  }
}

function routingOptionLabel(option: RoutingOption) {
  switch (option.labelKind) {
    case 'all_enabled_keys': return '全部启用密钥'
    case 'no_key_required': return '无需密钥'
    case 'disabled_channel': return `${option.channelName}（停用）`
    default: return option.label
  }
}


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
      description: <p>删除 {remove.name}？请先从模型候选列表移除对该渠道的引用。</p>,
      run: async () => {
        await api.deleteModelChannel({id: remove.id})
        await panel.refresh()
      },
    }} />}
  </>
}

function ChannelEditor({value, close, refresh}: {value?: ModelChannel; close: () => void; refresh: () => Promise<void>}) {
  const [keys, setKeys] = useState<(CredentialDraft & {row: string; id: string; hasSecret: boolean})[]>(() =>
    (value?.keys ?? []).map(key => ({row: rowID(), id: key.id, name: key.name, enabled: key.enabled, stored: true, hasSecret: key.hasSecret})))
  const [headers, setHeaders] = useState<(CredentialDraft & {row: string})[]>(() =>
    (value?.headers ?? []).map(header => ({row: rowID(), name: header.name, stored: true})))
  const [parameters, setParameters] = useState(!value?.hasParameters)
  const needsValues = value && (value.keys.some(key => key.hasSecret) || value.headers.length > 0)
  const credentials = usePanel(async signal => {
    if (!needsValues) return
    const stored = await api.revealModelChannelValues({channelId: value.id}, {signal})
    if (value.keys.some(key => key.hasSecret && !Object.hasOwn(stored.keys, key.id)) ||
        value.headers.some(header => !Object.hasOwn(stored.headers, header.name))) {
      throw new DisplayError('密钥或请求头读取不完整')
    }
    return stored
  })
  const status = credentials.busy ? '正在读取…' : credentials.error
  const [selection, setSelection] = useState(() => channelModels(
    value?.models ?? [], value?.protocols ?? ['responses'], value?.modelProtocols?.overrides))
  const {models, protocols: selectedProtocols, modelProtocols: {overrides}} = selection
  const [manual, setManual] = useState('')
  const modelId = manual.trim()
  const duplicate = models.includes(modelId)
  const full = models.length >= channelModelLimit
  const [catalog, setCatalog] = useState<DiscoverChannelModelsResponse>()
  const [catalogError, setCatalogError] = useState('')
  const report = useErrorReporter()
  const [loading, setLoading] = useState(false)
  const pending = useRef<AbortController>(null)
  useEffect(() => () => pending.current?.abort(), [])

  function invalidateDiscovery() {
    pending.current?.abort()
    setLoading(false)
    setCatalog(undefined)
    setCatalogError('')
  }

  function changeModels(next: string[], protocols = selectedProtocols, choices = overrides) {
    invalidateDiscovery()
    setSelection(channelModels(next, protocols, choices))
  }

  function addManual() {
    if (!modelId || duplicate || full) return
    changeModels([...models, modelId])
    setManual('')
  }

  function draft(data: FormData) {
    return {
      id: value?.id, name: field(data, 'name'), endpoint: field(data, 'endpoint'), enabled: data.has('enabled'),
      ...selection, ...channelCredentials(keys, headers),
      parametersJson: parameters ? field(data, 'parameters') : undefined,
    }
  }

  async function discover(form: HTMLFormElement | null) {
    if (!form || loading) return
    const channel = draft(new FormData(form))
    if (!channel.endpoint) {
      setCatalogError('请先填写上游 API 地址')
      return
    }
    const request = new AbortController()
    pending.current = request
    setLoading(true)
    setCatalogError('')
    try {
      const result = await api.discoverChannelModels({channel, limit: pageSize}, {signal: request.signal})
      if (request.signal.aborted) return
      if (result.total) setCatalog(result)
      else setCatalogError('暂无可添加的上游模型')
    } catch (reason) {
      if (!request.signal.aborted) {
        if (isFormError(reason)) setCatalogError(message(reason))
        else report(reason)
      }
    } finally {
      if (!request.signal.aborted) setLoading(false)
    }
  }

  return <>
    <EditDialog className="model-editor" title={value ? '编辑模型渠道' : '新建模型渠道'} close={close} save={async data => {
      if (!selectedProtocols.length) throw new DisplayError('至少选择一种上游协议')
      if (!models.length) throw new DisplayError('至少选择一个可用上游模型')
      await api.putModelChannel({channel: draft(data)})
      await refresh()
    }}>
      <SettingsGroup className="config-section admin-form-group" title="连接" headingLevel="h3"
        actions={<Switch label="启用渠道" name="enabled" defaultChecked={value?.enabled ?? true} />}>
        <div className="config-grid">
          <label>渠道名称<input name="name" required maxLength={120} defaultValue={value?.name} /></label>
          <label>上游 API 地址<input name="endpoint" type="url" required defaultValue={value?.endpoint}
            placeholder="https://upstream.example/v1" onChange={invalidateDiscovery} /></label>
        </div>
        <ChipSelect label="上游协议" options={protocolOptions} value={selectedProtocols} change={next => changeModels(models, next)} />
      </SettingsGroup>
      {credentials.error && <div className="panel-actions" role="alert">
        密钥或请求头读取失败<button type="button" className="chip" onClick={() => void credentials.refresh()}>重试</button>
      </div>}
      <SettingsGroup className="config-section admin-form-group" title={'密钥（' + keys.length + '）'} headingLevel="h3" actions={
        <TooltipButton className="icon" label="添加密钥" onClick={() => {
          invalidateDiscovery()
          setKeys([...keys, {id: '', name: '', stored: false, hasSecret: false, enabled: true, row: rowID()}])
        }}><PlusIcon /></TooltipButton>
      }>
        {keys.map(key => <CredentialLine key={key.row} kind="密钥" draft={key}
          storedValue={key.hasSecret ? credentials.data?.keys[key.id] : undefined} status={key.hasSecret ? status : undefined}
          change={next => {
            invalidateDiscovery()
            setKeys(keys.map(item => item === key ? {...item, ...next} : item))
          }}
          remove={() => {
            invalidateDiscovery()
            setKeys(keys.filter(item => item !== key))
          }} />)}
      </SettingsGroup>
      <SettingsDisclosure title="自定义请求头与参数" open={headers.length > 0 || !!value?.hasParameters || undefined}>
        <div className="config-advanced-fields">
          <button type="button" className="chip" onClick={() => {
            invalidateDiscovery()
            setHeaders([...headers, {name: '', stored: false, row: rowID()}])
          }}><PlusIcon aria-hidden="true" />添加请求头</button>
          {headers.map(header => <CredentialLine key={header.row} kind="请求头" draft={header}
            storedValue={header.stored ? credentials.data?.headers[header.name] : undefined} status={header.stored ? status : undefined}
            change={next => {
              invalidateDiscovery()
              setHeaders(headers.map(item => item === header ? {...item, ...next} : item))
            }}
            remove={() => {
              invalidateDiscovery()
              setHeaders(headers.filter(item => item !== header))
            }} />)}
          {value?.hasParameters && <Switch label="替换已存参数" checked={parameters} onChange={event => setParameters(event.target.checked)} />}
          {parameters && <label>自定义 JSON 参数<RoundedTextarea name="parameters" rows={3} spellCheck={false} placeholder={'{"temperature": 0.7}'} /></label>}
        </div>
      </SettingsDisclosure>
      <SettingsGroup className="config-section admin-form-group" title={'可用模型（' + models.length + '）'} headingLevel="h3" actions={
        <button type="button" className="chip" disabled={loading || full} onClick={event => void discover(event.currentTarget.form)}>
          <DownloadIcon aria-hidden="true" />{loading ? '正在拉取…' : '拉取模型'}
        </button>
      }>
        {catalogError && <p className="error" role="alert">{catalogError}</p>}
        <div className="channel-model-add">
          <input aria-label="模型 ID" placeholder="输入模型 ID" spellCheck={false} autoComplete="off" maxLength={255}
            value={manual} onChange={event => setManual(event.target.value)} onKeyDown={event => {
              if (event.key !== 'Enter' || event.nativeEvent.isComposing) return
              event.preventDefault()
              addManual()
            }} />
          <button type="button" className="chip" disabled={!modelId || duplicate || full} onClick={addManual}>
            <PlusIcon aria-hidden="true" />添加
          </button>
        </div>
        {duplicate && <span role="status" className="subtle">该模型已添加</span>}
        {full && <span role="status" className="subtle">每个渠道最多添加 {channelModelLimit} 个模型</span>}
        {models.length > 0 && <ul className="channel-model-list" aria-label="可用上游模型">
          {models.map(id => <li key={id}>
            <span>{id}</span>
            {selectedProtocols.length > 1 ?
              <select aria-label={id + ' 的出口协议'} value={Object.hasOwn(overrides, id) ? overrides[id] : ''}
                onChange={event => changeModels(models, selectedProtocols, {...overrides, [id]: event.target.value})}>
                <option value="">跟随渠道</option>
                {protocolOptions.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select> :
              <span className="subtle">{protocolOptions.find(option => option.value === selectedProtocols[0])?.label}</span>}
            <TooltipButton className="icon danger" label={'移除模型 ' + id}
              onClick={() => changeModels(models.filter(model => model !== id))}><TrashIcon /></TooltipButton>
          </li>)}
        </ul>}
      </SettingsGroup>
    </EditDialog>
    {catalog && <ChannelModelPicker catalog={catalog} excluded={models} close={() => setCatalog(undefined)}
      add={selected => {
        if (selected.has(modelId)) setManual('')
        changeModels([...models, ...selected])
      }} />}
  </>
}

function ChannelModelPicker({catalog, excluded, close, add}: {
  catalog: DiscoverChannelModelsResponse
  excluded: string[]
  close: () => void
  add: (ids: Set<string>) => void
}) {
  const input = useRef<HTMLInputElement>(null)
  const [search, setSearch] = useState('')
  const [offset, setOffset] = useState(0)
  const [selected, setSelected] = useState(() => new Set<string>())
  const pageKey = JSON.stringify([search, offset])
  const page = usePanel(async signal => {
    if (!search.trim() && !offset) return {models: catalog.models, total: catalog.total}
    const result = await routingOptions('discovery', catalog.discoveryId, excluded)(search, offset, signal)
    return {models: result.options.map(option => option.value), total: result.total}
  }, pageKey)
  const {models = [], total = 0} = page.data ?? {}
  const all = models.length > 0 && models.every(id => selected.has(id))
  const remaining = channelModelLimit - excluded.length
  const overLimit = selected.size > remaining
  return <Dialog title="选择上游模型" className="channel-discovery" close={close} initialFocus={input}>
    <div className="panel-edit">
      <input ref={input} type="search" aria-label="搜索模型" placeholder="搜索模型" spellCheck={false} value={search}
        onChange={event => { setSearch(event.target.value); setOffset(0) }} />
    </div>
    <PanelStatus {...page} />
    {!page.busy && !page.error && (models.length ? <>
      <div className="channel-discovery-toolbar">
        <label><Checkbox checked={all} onChange={event => setSelected(selectModels(selected, models, event.target.checked))} />全选本页</label>
        <span className="subtle">{offset + 1}–{offset + models.length} / {total}</span>
      </div>
      <div className="channel-discovery-list" key={pageKey}>
        {models.map(id => <label key={id}><Checkbox checked={selected.has(id)}
          onChange={event => setSelected(selectModels(selected, [id], event.target.checked))} />
          <span>{id}</span>
        </label>)}
      </div>
      <Pager previous={offset ? () => setOffset(offset - pageSize) : undefined}
        next={offset + models.length < total ? () => setOffset(offset + pageSize) : undefined} />
    </> : <p className="subtle" role="status">没有匹配的模型</p>)}
    {overLimit && <p className="error" role="alert">本渠道还可添加 {remaining} 个模型</p>}
    <div className="dialog-actions">
      <button type="button" className="chip" onClick={close}>取消</button>
      <button type="button" className="primary" disabled={!selected.size || overLimit}
        onClick={() => add(selected)}>加入所选（{selected.size}）</button>
    </div>
  </Dialog>
}

type Candidate = Pick<ModelCandidate,'channelId'|'upstreamModel'|'keyId'|'channelName'|'keyName'>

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
      <button type="button" className="primary" onClick={() => setEdit('new')}><PlusIcon aria-hidden="true" />新建模型</button>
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
    {edit && <ModelEditor value={edit==='new'?undefined:edit} currency={panel.data?.billingCurrency??''} close={()=>setEdit(undefined)} refresh={panel.refresh} />}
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

function ModelEditor({value,currency,close,refresh}: {value?:ManagedModel;currency:string;close:()=>void;refresh:()=>Promise<void>}) {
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
