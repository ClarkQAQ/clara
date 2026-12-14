import { create } from '@bufbuild/protobuf'
import { useId, useRef, useState } from 'react'
import { api } from './api'
import { AdminEntityButton, AdminRefreshButton, type AdminHeading } from './admin-components'
import { ByteSizeInput, DurationInput, IntegerSetting } from './admin-settings-inputs'
import { byteSizeSetting, durationSetting, settingInteger } from './admin-settings-values'
import { ConfirmAction } from './dialog'
import { DisplayError } from './errors'
import { useErrorReporter } from './error-provider'
import { RoundedTextarea, Switch } from './form-controls'
import { EditIcon, PlusIcon, TrashIcon } from './openai-icons'
import { DataTable, EditDialog, field, PanelStatus, RowActions, usePanel } from './panels'
import { RuntimeSpeechSettingsSchema, type RuntimeSpeechSettings, type ToolChannel } from './rpc/cloud/v1/runtime_settings_pb'
import { SettingRow, SettingsGroup, SettingsTabPanels, StatusLabel } from './settings-components'
import { toolKinds, toolProviderLabel, type ToolKind } from './tool-rights'

const choices = {search: ['deepseek', 'openserp'], speech: ['deepseek', 'breeze'], document: ['deepseek']} as const
const units = {search: '千次', speech: '万计费字符', document: '千页'}
const pricePattern = String.raw`(0|[1-9][0-9]{0,11})(\.[0-9]{1,8})?`

export function ToolChannels({heading}: {heading: AdminHeading}) {
  const [tab, select] = useState<ToolKind>('search')
  const [edit, setEdit] = useState<ToolChannel | 'new'>()
  const [remove, setRemove] = useState<ToolChannel>()
  const [saving, setSaving] = useState(false)
  const report = useErrorReporter()
  const panel = usePanel(async signal => {
    const [result, {settings}] = await Promise.all([api.listToolChannels({}, {signal}), api.getRuntimeSettings({}, {signal})])
    if (!settings?.tools) throw new DisplayError('工具设置不可用')
    return {...result, tools: settings.tools, revision: settings.revision}
  })
  const data = panel.data
  const title = toolKinds.find(item => item.id === tab)!.label
  async function refresh() {
    await panel.refresh(true)
    window.dispatchEvent(new Event('billing-changed'))
  }
  async function toggle(enabled: boolean) {
    if (!data) return
    setSaving(true)
    try {
      await api.updateRuntimeSettings({revision: data.revision, group: {case: 'tools', value: {...data.tools, [tab]: enabled}}})
    } catch (error) {
      report(error)
    } finally {
      await refresh()
      setSaving(false)
    }
  }
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button className="primary" disabled={!data} onClick={() => setEdit('new')}><PlusIcon />新建工具渠道</button>
    </>)}
    <SettingsTabPanels label="工具渠道" active={tab} tabs={toolKinds} select={select}>
      <PanelStatus {...panel} />
      {data && <>
        <SettingRow label={title} controlId="tool-enabled">
          <Switch id="tool-enabled" visuallyHiddenLabel label={'启用' + title} checked={data.tools[tab]}
            disabled={saving} onChange={e => void toggle(e.target.checked)} />
        </SettingRow>
        <DataTable variant="workspace" label={title + '渠道'} empty="暂无渠道"
          columns={['渠道', '提供商', '状态', '单价（' + data.billingCurrency + ' / ' + units[tab] + '）', '操作']}
          rows={data.channels.filter(c => c.kind === tab).map(c => ({id: c.id, cells: [
            <AdminEntityButton label={c.name} detail={c.endpoint} onClick={() => setEdit(c)} />,
            toolProviderLabel(c.provider),
            <StatusLabel tone={c.enabled ? 'success' : 'neutral'}>{c.enabled ? '已启用' : '已停用'}</StatusLabel>,
            tab === 'search' ? '搜索 ' + c.price + (c.fetchEnabled ? ' · 抓取 ' + c.fetchPrice : '') : c.price,
            <RowActions label={c.name + '的操作'} items={[
              {id: 'edit', label: '编辑', icon: <EditIcon />, action: () => setEdit(c)},
              {id: 'delete', label: '删除', icon: <TrashIcon />, danger: true, action: () => setRemove(c)},
            ]} />,
          ]}))} />
      </>}
    </SettingsTabPanels>
    {edit && data && <ChannelEditor kind={tab} value={edit === 'new' ? undefined : edit}
      currency={data.billingCurrency} close={() => setEdit(undefined)} refresh={refresh} />}
    {remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: '删除工具渠道', description: '删除「' + remove.name + '」及其配置？', label: '删除渠道', danger: true,
      run: async () => {
        await api.deleteToolChannel({id: remove.id, revision: remove.revision})
        await refresh()
      },
    }} />}
  </>
}

function ChannelEditor({kind, value, currency, close, refresh}: {
  kind: ToolKind; value?: ToolChannel; currency: string; close: () => void; refresh: () => Promise<void>
}) {
  const [provider, choose] = useState(value?.provider ?? choices[kind][0])
  const [fetch, setFetch] = useState(value?.fetchEnabled ?? false)
  const [changeKey, setChangeKey] = useState(!value?.hasSecret)
  const deepseek = provider === 'deepseek'
  const voice = value?.voice ?? create(RuntimeSpeechSettingsSchema, {
    cfgScale: 1, seed: 42n, requestTimeout: '10m', maxAudioBytes: 256n << 20n,
    voices: deepseek ? [{alias: '海星', id: 'stella'}, {alias: '暗潮', id: 'tide'}] : [],
  })
  return <EditDialog className="model-editor" close={close} title={value ? '编辑工具渠道' : '新建工具渠道'}
    save={async form => {
      await api.putToolChannel({channel: {
        id: value?.id, revision: value?.revision, kind, provider, name: field(form, 'name'), enabled: form.has('enabled'),
        endpoint: field(form, 'endpoint'), secret: form.has('secret') ? field(form, 'secret') : undefined,
        price: field(form, 'price'), fetchEnabled: fetch, fetchPrice: fetch ? field(form, 'fetchPrice') : value?.fetchPrice,
        voice: kind === 'speech' ? speechValues(form) : undefined,
        wsUrl: field(form, 'wsUrl'), filterMarkdown: form.has('filterMarkdown'),
      }})
      await refresh()
    }}>
    <SettingsGroup className="config-section admin-form-group" title="连接" headingLevel="h3"
      actions={<Switch label="启用渠道" name="enabled" defaultChecked={value?.enabled ?? true} />}>
      <div className="config-grid">
        <label>渠道名称<input name="name" required defaultValue={value?.name} /></label>
        <label>提供商<select value={provider} disabled={!!value || choices[kind].length === 1} onChange={event => choose(event.target.value)}>
          {choices[kind].map(key => <option key={key} value={key}>{toolProviderLabel(key)}</option>)}
        </select></label>
      </div>
      <label>服务地址<input key={provider} name="endpoint" type="url" required
        defaultValue={value?.endpoint ?? (deepseek ? 'https://api.deepseek.com' : '')} /></label>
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
      <SpeechFields key={provider} settings={voice} deepseek={deepseek} />
    </SettingsGroup>}
  </EditDialog>
}

function speechValues(form: FormData) {
  const aliases = form.getAll('voiceAlias')
  const ids = form.getAll('voiceId')
  const voices = aliases.map((alias, index) => ({alias: String(alias).trim(), id: String(ids[index]).trim()}))
  const seenAliases = new Set<string>()
  for (const [index, {alias, id}] of voices.entries()) {
    if (!/^[\p{L}\p{N}\p{M}_-]{1,64}$/u.test(alias) || !/^[a-zA-Z0-9_-]{1,64}$/.test(id)) {
      throw new DisplayError(`第 ${index + 1} 个音色的别名或 ID 格式无效`)
    }
    if (seenAliases.has(alias)) throw new DisplayError(`音色别名「${alias}」重复`)
    seenAliases.add(alias)
  }
  const cfgScale = Number(field(form, 'cfgScale'))
  if (!Number.isFinite(cfgScale) || cfgScale < 0) throw new DisplayError('引导强度须为非负有限数值')
  return {
    voices, defaultVoice: voices[Number(field(form, 'defaultVoice'))]?.alias ?? '',
    instruction: field(form, 'instruction'), cfgScale,
    seed: settingInteger(field(form, 'seed') || '0', '采样种子', -9223372036854775808n),
    requestTimeout: durationSetting(form, 'requestTimeout', '请求超时'),
    maxAudioBytes: byteSizeSetting(form, 'maxAudioBytes', '单次合成音频上限'),
  }
}

function SpeechFields({settings, deepseek}: {settings: RuntimeSpeechSettings; deepseek: boolean}) {
  const id = useId()
  const [voices, setVoices] = useState(() => settings.voices.map((voice, key) => ({alias: voice.alias, id: voice.id, key})))
  const [defaultKey, setDefaultKey] = useState(() => voices.find(voice => voice.alias === settings.defaultVoice)?.key)
  const nextKey = useRef(voices.length)
  const defaultIndex = Math.max(0, voices.findIndex(voice => voice.key === defaultKey))

  function rename(key: number, alias: string) {
    setVoices(current => current.map(voice => voice.key === key ? {...voice, alias} : voice))
  }

  return <>
    <div className="runtime-voices">
      <div className="runtime-voices-heading">
        <h3>音色</h3>
        {!deepseek && <button type="button" className="chip" onClick={() => {
          const key = nextKey.current++
          setVoices(current => [...current, {alias: '', id: '', key}])
        }}><PlusIcon />添加音色</button>}
      </div>
      {voices.map((voice, index) => <div className="runtime-voice-row" key={voice.key}>
        <label>别名<input name="voiceAlias" required value={voice.alias} onChange={event => rename(voice.key, event.target.value)} /></label>
        <label>音色 ID<input name="voiceId" readOnly={deepseek} required defaultValue={voice.id} /></label>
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
    {!deepseek && <>
      <SettingRow label="朗读指令" controlId={`${id}-instruction`} className="runtime-setting-field">
        <RoundedTextarea id={`${id}-instruction`} name="instruction" rows={2} defaultValue={settings.instruction} />
      </SettingRow>
      <SettingRow label="引导强度（CFG）" controlId={`${id}-cfg`} className="runtime-setting-field">
        <input id={`${id}-cfg`} name="cfgScale" type="number" step="any" min="0" required defaultValue={settings.cfgScale} />
      </SettingRow>
      <IntegerSetting name="seed" label="采样种子" value={settings.seed} signed />
    </>}
    <SettingRow label="请求超时" className="runtime-setting-field">
      <DurationInput name="requestTimeout" label="请求超时" value={settings.requestTimeout} />
    </SettingRow>
    <SettingRow label="单次合成音频上限" description="不限填 0" className="runtime-setting-field">
      <ByteSizeInput name="maxAudioBytes" label="单次合成音频上限" value={settings.maxAudioBytes} />
    </SettingRow>
  </>
}
