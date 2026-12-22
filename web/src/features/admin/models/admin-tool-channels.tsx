import { create } from '@bufbuild/protobuf'
import { useId, useRef, useState } from 'react'
import { api } from '../../../shared/api/api'
import { AdminEntityButton, AdminRefreshButton, type AdminHeading } from '../admin-components'
import { ByteSizeInput, DurationInput, IntegerSetting } from '../system/admin-settings-inputs'
import { byteSizeSetting, durationSetting, settingInteger } from '../system/admin-settings-values'
import { ConfirmAction } from '../../../shared/ui/dialog'
import { DisplayError } from '../../../shared/errors/errors'
import { RoundedTextarea, Switch } from '../../../shared/ui/form-controls'
import { EditIcon, PlusIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { DataTable, RowActions } from '../../../shared/ui/forms/table'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field } from '../../../shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../shared/ui/forms/panels'
import { RuntimeSpeechSettingsSchema, type RuntimeSpeechSettings, type ToolChannel } from '../../../rpc/cloud/v1/runtime_settings_pb'
import { SettingRow, SettingsGroup, SettingsTabPanels, StatusLabel } from '../../../shared/ui/forms/settings-components'
import { pricePattern } from './admin-channel-values'
import { McpChannelEditor, mcpTransportLabel } from './mcp-channel-editor'
import { AudioID, useAudioCatalog } from './audio-catalog'
import { ProcessingLimits, scopeOverrides } from './processing-limits'
import { LimitLabel } from '../system/limit-fields'
import { toolKinds, toolProviderLabel, type ToolKind } from '../../billing/tool-rights'

const choices = {search: ['deepseek', 'openserp'], speech: ['deepseek', 'breeze', 'audiocpp'], asr: ['deepseek', 'audiocpp'], document: ['deepseek']} as const
const units = {search: '千次', speech: '万计费字符', asr: '音频小时', document: '千页', mcp: '千次'}
const tabs = [...toolKinds, {id: 'mcp', label: 'MCP'}] as const

export function ToolChannels({heading}: {heading: AdminHeading}) {
  const [tab, select] = useState<ToolKind | 'mcp'>('search')
  const [edit, setEdit] = useState<ToolChannel | 'new'>()
  const [remove, setRemove] = useState<ToolChannel>()
  const panel = usePanel(signal => api.listToolChannels({}, {signal}))
  const data = panel.data
  const title = tabs.find(item => item.id === tab)!.label
  async function refresh() {
    await panel.refresh(true)
    window.dispatchEvent(new Event('billing-changed'))
  }
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button className="primary" disabled={!data} onClick={() => setEdit('new')}><PlusIcon />新建工具渠道</button>
    </>)}
    <SettingsTabPanels label="工具渠道" active={tab} tabs={tabs} select={select}>
      <PanelStatus {...panel} />
      {data && <DataTable variant="workspace" label={title + '渠道'} empty="暂无渠道"
        columns={[tab === 'mcp' ? '服务' : '渠道', tab === 'mcp' ? '连接方式' : '提供商', '状态', (tab === 'mcp' ? '默认单价（' : '单价（') + data.billingCurrency + ' / ' + units[tab] + '）', '操作']}
        rows={data.channels.filter(c => c.kind === tab).map(c => ({id: c.id, cells: [
          <AdminEntityButton label={c.name} detail={c.endpoint} onClick={() => setEdit(c)} />,
          tab === 'mcp' ? <span>{mcpTransportLabel(c.mcpTransport)}<small>已启用 {c.mcpTools.filter(t => t.enabled).length} / {c.mcpTools.length} 项工具</small></span>
            : toolProviderLabel(c.provider),
          <StatusLabel tone={c.enabled ? 'success' : 'neutral'}>{c.enabled ? '已启用' : '已停用'}</StatusLabel>,
          tab === 'search' ? '搜索 ' + c.price + (c.fetchEnabled ? ' · 抓取 ' + c.fetchPrice : '') : c.price,
          <RowActions label={c.name + '的操作'} items={[
            {id: 'edit', label: '编辑', icon: <EditIcon />, action: () => setEdit(c)},
            {id: 'delete', label: '删除', icon: <TrashIcon />, danger: true, action: () => setRemove(c)},
          ]} />,
        ]}))} />}
    </SettingsTabPanels>
    {edit && data && tab === 'mcp' && <McpChannelEditor value={edit === 'new' ? undefined : edit}
      currency={data.billingCurrency} close={() => setEdit(undefined)} refresh={refresh} />}
    {edit && data && tab !== 'mcp' && <ChannelEditor kind={tab} value={edit === 'new' ? undefined : edit}
      defaults={data.defaultLimits} currency={data.billingCurrency} close={() => setEdit(undefined)} refresh={refresh} />}
    {remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: '删除工具渠道', description: '删除「' + remove.name + '」及其配置？', label: '删除渠道', danger: true,
      run: async () => {
        await api.deleteToolChannel({id: remove.id, revision: remove.revision})
        await refresh()
      },
    }} />}
  </>
}

function ChannelEditor({kind, value, defaults, currency, close, refresh}: {
  kind: ToolKind; value?: ToolChannel; defaults: Record<string, bigint>; currency: string; close: () => void; refresh: () => Promise<void>
}) {
  const [provider, choose] = useState(value?.provider ?? choices[kind][0])
  const [fetch, setFetch] = useState(value?.fetchEnabled ?? false)
  const [changeKey, setChangeKey] = useState(!value?.hasSecret)
  const catalog = useAudioCatalog(kind, value?.model)
  const audioCPP = provider === 'audiocpp'
  const deepseek = provider === 'deepseek'
  const voice = value?.voice ?? create(RuntimeSpeechSettingsSchema, {
    cfgScale: 1, seed: 42n, requestTimeout: '10m', maxAudioBytes: 256n << 20n,
    voices: deepseek ? [{alias: '海星', id: 'stella'}, {alias: '暗潮', id: 'tide'}] : audioCPP ? [{alias: '默认'}] : [],
  })
  return <EditDialog className="model-editor" close={close} title={value ? '编辑工具渠道' : '新建工具渠道'}
    save={async form => {
      await api.putToolChannel({channel: {
        id: value?.id, revision: value?.revision, kind, provider, name: field(form, 'name'), enabled: form.has('enabled'),
        endpoint: field(form, 'endpoint'), model: field(form, 'model'), secret: form.has('secret') ? field(form, 'secret') : undefined,
        price: field(form, 'price'), fetchEnabled: fetch, fetchPrice: fetch ? field(form, 'fetchPrice') : value?.fetchPrice,
        limitOverrides: scopeOverrides(form, kind),
        voice: kind === 'speech' ? speechValues(form) : undefined,
        wsUrl: field(form, 'wsUrl'), filterMarkdown: form.has('filterMarkdown'),
      }})
      await refresh()
    }}>
    <SettingsGroup className="config-section admin-form-group" title="连接" headingLevel="h3"
      actions={<Switch label="启用渠道" name="enabled" defaultChecked={value?.enabled ?? true} />}>
      <div className="config-grid">
        <label>渠道名称<input name="name" required defaultValue={value?.name} /></label>
        <label>提供商<select value={provider} disabled={!!value || choices[kind].length === 1} onChange={event => {
          catalog.invalidate()
          choose(event.target.value)
        }}>
          {choices[kind].map(key => <option key={key} value={key}>{toolProviderLabel(key)}</option>)}
        </select></label>
      </div>
      <label>服务地址<input key={provider} name="endpoint" type="url" required onChange={() => catalog.invalidate()}
        defaultValue={value?.endpoint ?? (deepseek ? 'https://api.deepseek.com' : '')} /></label>
      {audioCPP && <>
        <div className="audio-model-row">
          <AudioID name="model" label="模型 ID" value={catalog.model} change={catalog.changeModel} options={catalog.models} />
          {catalog.button('models')}
        </div>
        {catalog.status('models')}
      </>}
      {deepseek && <>
        {value?.hasSecret && <Switch label="替换已存密钥" checked={changeKey} onChange={e => setChangeKey(e.target.checked)} />}
        {changeKey && <label>API 密钥<input type="password" autoComplete="off" name="secret" /></label>}
      </>}
      {provider === 'breeze' && <label>WebSocket 地址（可选）<input name="wsUrl" type="url" defaultValue={value?.wsUrl} /></label>}
    </SettingsGroup>
    <SettingsGroup className="config-section admin-form-group" title="计费" headingLevel="h3"
      actions={kind === 'search' && <Switch label="网页抓取" checked={fetch} onChange={e => setFetch(e.target.checked)} />}>
      <div className="config-grid">
        <label>{kind === 'search' ? '搜索单价' : '单价'}（{currency} / {units[kind]}）
          <input name="price" inputMode="decimal" required pattern={pricePattern} defaultValue={value?.price ?? '0'} />
        </label>
        {kind === 'search' && <label style={fetch ? undefined : {display: 'none'}}>抓取单价（{currency} / 千次）
          <input name="fetchPrice" inputMode="decimal" disabled={!fetch} required pattern={pricePattern} defaultValue={value?.fetchPrice ?? '0'} />
        </label>}
      </div>
    </SettingsGroup>
    {kind === 'speech' && <SettingsGroup className="config-section admin-form-group" title="语音合成" headingLevel="h3"
      actions={deepseek && <Switch label="过滤 Markdown" name="filterMarkdown" defaultChecked={value?.filterMarkdown ?? true} />}>
      <SpeechFields key={provider} settings={voice} deepseek={deepseek} catalog={audioCPP ? catalog : undefined} />
    </SettingsGroup>}
    <ProcessingLimits scope={kind} defaults={defaults} overrides={value?.limitOverrides}>
      {kind === 'speech' && <>
        <SettingRow label={<LimitLabel label="请求超时" description="等待语音服务完成单次合成请求的最长时间。" />} className="runtime-setting-field">
          <DurationInput name="requestTimeout" label="请求超时" value={voice.requestTimeout} />
        </SettingRow>
        <SettingRow label={<LimitLabel label="单次合成音频上限" description="一次合成请求返回的音频总大小，超过时停止接收。" />}
          description="不限填 0" className="runtime-setting-field">
          <ByteSizeInput name="maxAudioBytes" label="单次合成音频上限" value={voice.maxAudioBytes} />
        </SettingRow>
      </>}
    </ProcessingLimits>
  </EditDialog>
}

function speechValues(form: FormData) {
  const aliases = form.getAll('voiceAlias')
  const ids = form.getAll('voiceId')
  const sources = form.getAll('voiceSource')
  const voices = aliases.map((alias, index) => ({
    alias: String(alias).trim(), id: String(ids[index]).trim(), builtin: sources[index] === 'builtin',
  }))
  const seenAliases = new Set<string>()
  for (const [index, {alias, id, builtin}] of voices.entries()) {
    const invalidID = form.has('model') ? builtin && !id : !/^[a-zA-Z0-9_-]{1,64}$/.test(id)
    if (!/^[\p{L}\p{N}\p{M}_-]{1,64}$/u.test(alias) || invalidID) {
      throw new DisplayError(`第 ${index + 1} 个音色的别名或 ID 格式无效`)
    }
    if (seenAliases.has(alias)) throw new DisplayError(`音色别名「${alias}」重复`)
    seenAliases.add(alias)
  }
  const cfgScale = Number(field(form, 'cfgScale'))
  if (!Number.isFinite(cfgScale) || cfgScale < 0) throw new DisplayError('引导强度须为非负有限数值')
  const sampleRate = Number(field(form, 'sampleRate'))
  const channels = Number(field(form, 'channels'))
  if (!!sampleRate !== !!channels) throw new DisplayError('请同时设置采样率和声道数')
  return {
    sampleRate, channels, voices, defaultVoice: voices[Number(field(form, 'defaultVoice'))]?.alias ?? '',
    instruction: field(form, 'instruction'), cfgScale,
    seed: settingInteger(field(form, 'seed') || '0', '采样种子', -9223372036854775808n),
    requestTimeout: durationSetting(form, 'requestTimeout', '请求超时'),
    maxAudioBytes: byteSizeSetting(form, 'maxAudioBytes', '单次合成音频上限'),
  }
}

function SpeechFields({settings, deepseek, catalog}: {
  settings: RuntimeSpeechSettings; deepseek: boolean; catalog?: ReturnType<typeof useAudioCatalog>
}) {
  const id = useId()
  const [voices, setVoices] = useState(() => settings.voices.map(({alias, id, builtin}, key) => ({alias, id, builtin, key})))
  const [defaultKey, setDefaultKey] = useState(() => voices.find(voice => voice.alias === settings.defaultVoice)?.key)
  const nextKey = useRef(voices.length)
  const hasPreset = voices.some(voice => !voice.builtin)
  const defaultIndex = Math.max(0, voices.findIndex(voice => voice.key === defaultKey))

  function update(key: number, patch: Partial<typeof voices[number]>) {
    setVoices(current => current.map(voice => voice.key === key ? {...voice, ...patch} : voice))
  }

  return <>
    <div className="runtime-voices">
      <div className="runtime-voices-heading">
        <h3>音色</h3>
        {catalog?.button('voices')}
        {!deepseek && <button type="button" className="chip" onClick={() => {
          const key = nextKey.current++
          setVoices(current => [...current, {alias: '', id: '', builtin: false, key}])
        }}><PlusIcon />添加音色</button>}
      </div>
      {catalog?.status('voices')}
      {voices.map((voice, index) => <div className="runtime-voice-row" data-audio={catalog ? '' : undefined} key={voice.key}>
        <label>别名<input name="voiceAlias" required value={voice.alias} onChange={event => update(voice.key, {alias: event.target.value})} /></label>
        {catalog ? <>
          <label>音色来源<select name="voiceSource" value={voice.builtin ? 'builtin' : 'preset'}
            onChange={event => update(voice.key, {builtin: event.target.value === 'builtin'})}>
            <option value="builtin">模型内置</option>
            <option value="preset">服务端预设</option>
          </select></label>
          <AudioID name="voiceId" label="音色 ID" value={voice.id} change={id => update(voice.key, {id})}
            options={catalog.voiceOptions(voice.builtin)} optional={!voice.builtin} />
        </> : <label>音色 ID<input name="voiceId" readOnly={deepseek} required defaultValue={voice.id} /></label>}
        {!deepseek && <button type="button" className="icon" aria-label={`移除音色 ${voice.alias || index + 1}`}
          onClick={() => {
            setVoices(current => current.filter(item => item.key !== voice.key))
          }}><TrashIcon /></button>}
      </div>)}
    </div>
    {voices.length > 0 && <SettingRow label="默认音色" controlId={`${id}-voice`} className="runtime-setting-field">
      <select id={`${id}-voice`} name="defaultVoice" value={defaultIndex} onChange={event => setDefaultKey(voices[Number(event.target.value)].key)}>
        {voices.map((voice, index) => <option key={voice.key} value={index}>{voice.alias || `音色 ${index + 1}`}</option>)}
      </select>
    </SettingRow>}
    {catalog && <div className="config-grid" style={hasPreset ? undefined : {display: 'none'}}>
      <label>预设采样率（Hz）<input name="sampleRate" disabled={!hasPreset} type="number" min="1" placeholder="自动" defaultValue={settings.sampleRate || ''} /></label>
      <label>预设声道<select name="channels" disabled={!hasPreset} defaultValue={settings.channels}>
        <option value="0">自动</option>
        <option value="1">单声道</option>
        <option value="2">双声道</option>
      </select></label>
    </div>}
    {!deepseek && !catalog && <>
      <SettingRow label="朗读指令" controlId={`${id}-instruction`} className="runtime-setting-field">
        <RoundedTextarea id={`${id}-instruction`} name="instruction" rows={2} defaultValue={settings.instruction} />
      </SettingRow>
      <SettingRow label="引导强度（CFG）" controlId={`${id}-cfg`} className="runtime-setting-field">
        <input id={`${id}-cfg`} name="cfgScale" type="number" step="any" min="0" required defaultValue={settings.cfgScale} />
      </SettingRow>
      <IntegerSetting name="seed" label="采样种子" value={settings.seed} signed />
    </>}
  </>
}
