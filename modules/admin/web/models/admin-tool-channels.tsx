import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { create } from '@bufbuild/protobuf'
import { useId, useRef, useState } from 'react'
import { api } from '../../../../web/src/shared/api/api'
import { AdminEntityButton, AdminRefreshButton, type AdminHeading } from '../admin-components'
import { ByteSizeInput, IntegerSetting } from '../system/admin-settings-inputs'
import { byteSizeSetting, settingInteger } from '../system/admin-settings-values'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { RoundedTextarea, Switch } from '../../../../web/src/shared/ui/form-controls'
import { EditIcon, PlusIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { DataTable, RowActions } from '../../../../web/src/shared/ui/forms/table'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { RuntimeSpeechSettingsSchema, type RuntimeSpeechSettings, type ToolChannel } from '../../../../web/src/rpc/cloud/v1/runtime_settings_pb'
import { SettingRow, SettingsGroup, SettingsTabPanels, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { pricePattern } from './admin-channel-values'
import { McpChannelEditor, mcpTransportLabel } from './mcp-channel-editor'
import { AudioID, useAudioCatalog } from './audio-catalog'
import { ProcessingLimits, scopeOverrides } from './processing-limits'
import { LimitLabel } from '../system/limit-fields'
import { toolKinds, toolProviderLabel, type ToolKind } from '@clara/billing/web/tool-rights'

const choices = {search: ['deepseek', 'openserp'], speech: ['deepseek', 'breeze', 'audiocpp'], asr: ['deepseek', 'audiocpp'], image: ['sdcpp'], document: ['deepseek']} as const
const units = {
  get search() { return t('admin.unit.thousandCalls') },
  get speech() { return t('admin.unit.characters') },
  get asr() { return t('admin.unit.hours') },
  get image() { return t('admin.unit.image') },
  get document() { return t('admin.unit.pages') },
  get mcp() { return t('admin.unit.thousandCalls') },
}
const tabs = [...toolKinds, {id: 'mcp', label: 'MCP'}] as const

export function ToolChannels({heading}: {heading: AdminHeading}) {
  const [tab, select] = useState<ToolKind | 'mcp'>('search')
  const [edit, setEdit] = useState<ToolChannel | 'new'>()
  const [remove, setRemove] = useState<ToolChannel>()
  const panel = usePanel(signal => api.listToolChannels({}, {signal}))
  usePageChange('models', () => void panel.refresh(true))
  const data = panel.data
  const title = tabs.find(item => item.id === tab)!.label
  async function refresh() {
    await panel.refresh(true)
    window.dispatchEvent(new Event('billing-changed'))
  }
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => void panel.refresh()} />
      <button className="primary" disabled={!data} onClick={() => setEdit('new')}><PlusIcon />{t('admin.tool.new')}</button>
    </>)}
    <SettingsTabPanels label={t('admin.tool.channel')} active={tab} tabs={tabs} select={select}>
      <PanelStatus {...panel} />
      {data && <DataTable variant="workspace" label={t('admin.channel.listFor', {title})} empty={t('admin.channel.empty')}
        columns={[tab === 'mcp' ? 'column.service' : 'column.channel', tab === 'mcp' ? 'column.transport' : 'column.provider', 'column.status', {id: 'unitPrice', label: t(tab === 'mcp' ? 'table.defaultUnitPrice' : 'table.unitPrice', {currency: data.billingCurrency, unit: units[tab]})}, 'column.actions']}
        rows={data.channels.filter(c => c.kind === tab).map(c => ({id: c.id, cells: [
          <AdminEntityButton label={c.name} detail={c.endpoint} onClick={() => setEdit(c)} />,
          tab === 'mcp' ? <span>{mcpTransportLabel(c.mcpTransport)}<small>{t('admin.tool.enabled', {enabled: c.mcpTools.filter(tool => tool.enabled).length, count: c.mcpTools.length})}</small></span>
            : toolProviderLabel(c.provider),
          <StatusLabel tone={c.enabled ? 'success' : 'neutral'}>{c.enabled ? t('admin.enabled') : t('admin.disabled')}</StatusLabel>,
          tab === 'search' ? t('admin.searchPrice', {price: c.price}) + (c.fetchEnabled ? ' · ' + t('admin.fetchPrice', {price: c.fetchPrice}) : '') : c.price,
          <RowActions label={t('admin.actions', {name: c.name})} items={[
            {id: 'edit', label: t('common.edit'), icon: <EditIcon />, action: () => setEdit(c)},
            {id: 'delete', label: t('common.delete'), icon: <TrashIcon />, danger: true, action: () => setRemove(c)},
          ]} />,
        ]}))} />}
    </SettingsTabPanels>
    {edit && data && tab === 'mcp' && <McpChannelEditor value={edit === 'new' ? undefined : edit}
      defaults={data.defaultLimits} currency={data.billingCurrency} close={() => setEdit(undefined)} refresh={refresh} />}
    {edit && data && tab !== 'mcp' && <ChannelEditor kind={tab} value={edit === 'new' ? undefined : edit}
      defaults={data.defaultLimits} currency={data.billingCurrency} close={() => setEdit(undefined)} refresh={refresh} />}
    {remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: t('admin.tool.delete'), description: t('admin.tool.confirmDelete', {name: remove.name}), label: t('admin.channel.delete'), danger: true,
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
  const scope = provider === 'breeze' ? 'breeze' : kind
  const audioCPP = provider === 'audiocpp'
  const deepseek = provider === 'deepseek'
  const voice = value?.voice ?? create(RuntimeSpeechSettingsSchema, {
    cfgScale: 1, seed: 42n, maxAudioBytes: 256n << 20n,
    voices: deepseek ? [{alias: t('admin.speech.stella'), id: 'stella'}, {alias: t('admin.speech.tide'), id: 'tide'}] : audioCPP ? [{alias: t('admin.default')}] : [],
  })
  return <EditDialog className="model-editor" close={close} title={value ? t('admin.tool.edit') : t('admin.tool.new')}
    save={async form => {
      await api.putToolChannel({channel: {
        id: value?.id, revision: value?.revision, kind, provider, name: field(form, 'name'), enabled: form.has('enabled'),
        endpoint: field(form, 'endpoint'), model: field(form, 'model'), secret: form.has('secret') ? field(form, 'secret') : undefined,
        price: field(form, 'price'), fetchEnabled: fetch, fetchPrice: fetch ? field(form, 'fetchPrice') : value?.fetchPrice,
        limitOverrides: scopeOverrides(form, scope),
        voice: kind === 'speech' ? speechValues(form) : undefined,
        wsUrl: field(form, 'wsUrl'), filterMarkdown: form.has('filterMarkdown'),
      }})
      await refresh()
    }}>
    <SettingsGroup className="config-section admin-form-group" title={t('admin.connection')} headingLevel="h3"
      actions={<Switch label={t('admin.channel.enable')} name="enabled" defaultChecked={value?.enabled ?? true} />}>
      <div className="config-grid">
        <label>{t('admin.channel.name')}<input name="name" required defaultValue={value?.name} /></label>
        <label>{t('admin.provider')}<select value={provider} disabled={!!value || choices[kind].length === 1} onChange={event => {
          catalog.invalidate()
          choose(event.target.value)
        }}>
          {choices[kind].map(key => <option key={key} value={key}>{toolProviderLabel(key)}</option>)}
        </select></label>
      </div>
      <label>{t('admin.channel.endpoint')}<input key={provider} name="endpoint" type="url" required onChange={() => catalog.invalidate()}
        defaultValue={value?.endpoint ?? (deepseek ? 'https://api.deepseek.com' : kind === 'image' ? 'http://127.0.0.1:8368' : '')} /></label>
      {audioCPP && <>
        <div className="audio-model-row">
          <AudioID name="model" label={t('admin.logs.modelId')} value={catalog.model} change={catalog.changeModel} options={catalog.models} />
          {catalog.button('models')}
        </div>
        {catalog.status('models')}
      </>}
      {kind === 'image' && <label>{t('admin.logs.modelId')}<input name="model" defaultValue={value?.model} placeholder="sd-cpp-local" /></label>}
      {(deepseek || kind === 'image') && <>
        {value?.hasSecret && <Switch label={t('admin.channel.replaceKey')} checked={changeKey} onChange={e => setChangeKey(e.target.checked)} />}
        {changeKey && <label>{t('admin.channel.key')}<input type="password" autoComplete="off" name="secret" /></label>}
      </>}
      {provider === 'breeze' && <label>{t('admin.channel.websocket')}<input name="wsUrl" type="url" defaultValue={value?.wsUrl} /></label>}
    </SettingsGroup>
    <SettingsGroup className="config-section admin-form-group" title={t('admin.nav.billing')} headingLevel="h3"
      actions={kind === 'search' && <Switch label={t('admin.channel.fetch')} checked={fetch} onChange={e => setFetch(e.target.checked)} />}>
      <div className="config-grid">
        <label>{t('admin.channel.unitPrice', {label: kind === 'search' ? t('admin.channel.searchPrice') : t('admin.request.unitPrice'), currency, unit: units[kind]})}
          <input name="price" inputMode="decimal" required pattern={pricePattern} defaultValue={value?.price ?? '0'} />
        </label>
        {kind === 'search' && <label style={fetch ? undefined : {display: 'none'}}>{t('admin.channel.fetchPrice', {currency})}
          <input name="fetchPrice" inputMode="decimal" disabled={!fetch} required pattern={pricePattern} defaultValue={value?.fetchPrice ?? '0'} />
        </label>}
      </div>
    </SettingsGroup>
    {kind === 'speech' && <SettingsGroup className="config-section admin-form-group" title={t('admin.speech')} headingLevel="h3"
      actions={deepseek && <Switch label={t('admin.speech.filter')} name="filterMarkdown" defaultChecked={value?.filterMarkdown ?? true} />}>
      <SpeechFields key={provider} settings={voice} deepseek={deepseek} catalog={audioCPP ? catalog : undefined} />
    </SettingsGroup>}
    <ProcessingLimits scope={scope} defaults={defaults} overrides={value?.limitOverrides}>
      {kind === 'speech' && <SettingRow label={<LimitLabel label={t('admin.speech.audioLimit')} description={t('admin.speech.audioLimitHint')} />}
          description={t('admin.unlimitedHint')} className="runtime-setting-field">
          <ByteSizeInput name="maxAudioBytes" label={t('admin.speech.audioLimit')} value={voice.maxAudioBytes} />
        </SettingRow>}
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
      throw new DisplayError(() => t('admin.speech.invalidVoice', {index: index + 1}))
    }
    if (seenAliases.has(alias)) throw new DisplayError(() => t('admin.speech.duplicateVoice', {alias}))
    seenAliases.add(alias)
  }
  const cfgScale = Number(field(form, 'cfgScale'))
  if (!Number.isFinite(cfgScale) || cfgScale < 0) throw new DisplayError(() => t('admin.speech.invalidScale'))
  const sampleRate = Number(field(form, 'sampleRate'))
  const channels = Number(field(form, 'channels'))
  if (!!sampleRate !== !!channels) throw new DisplayError(() => t('admin.speech.incompleteFormat'))
  return {
    sampleRate, channels, voices, defaultVoice: voices[Number(field(form, 'defaultVoice'))]?.alias ?? '',
    instruction: field(form, 'instruction'), cfgScale,
    seed: settingInteger(field(form, 'seed') || '0', t('admin.speech.seed'), -9223372036854775808n),
    requestTimeout: '',
    maxAudioBytes: byteSizeSetting(form, 'maxAudioBytes', t('admin.speech.audioLimit')),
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
        <h3>{t('admin.speech.voice')}</h3>
        {catalog?.button('voices')}
        {!deepseek && <button type="button" className="chip" onClick={() => {
          const key = nextKey.current++
          setVoices(current => [...current, {alias: '', id: '', builtin: false, key}])
        }}><PlusIcon />{t('admin.speech.addVoice')}</button>}
      </div>
      {catalog?.status('voices')}
      {voices.map((voice, index) => <div className="runtime-voice-row" data-audio={catalog ? '' : undefined} key={voice.key}>
        <label>{t('admin.speech.alias')}<input name="voiceAlias" required value={voice.alias} onChange={event => update(voice.key, {alias: event.target.value})} /></label>
        {catalog ? <>
          <label>{t('admin.speech.source')}<select name="voiceSource" value={voice.builtin ? 'builtin' : 'preset'}
            onChange={event => update(voice.key, {builtin: event.target.value === 'builtin'})}>
            <option value="builtin">{t('admin.speech.builtin')}</option>
            <option value="preset">{t('admin.speech.preset')}</option>
          </select></label>
          <AudioID name="voiceId" label={t('admin.speech.voiceId')} value={voice.id} change={id => update(voice.key, {id})}
            options={catalog.voiceOptions(voice.builtin)} optional={!voice.builtin} />
        </> : <label>{t('admin.speech.voiceId')}<input name="voiceId" readOnly={deepseek} required defaultValue={voice.id} /></label>}
        {!deepseek && <button type="button" className="icon" aria-label={t('admin.speech.removeVoice', {voice: voice.alias || index + 1})}
          onClick={() => {
            setVoices(current => current.filter(item => item.key !== voice.key))
          }}><TrashIcon /></button>}
      </div>)}
    </div>
    {voices.length > 0 && <SettingRow label={t('admin.speech.defaultVoice')} controlId={`${id}-voice`} className="runtime-setting-field">
      <select id={`${id}-voice`} name="defaultVoice" value={defaultIndex} onChange={event => setDefaultKey(voices[Number(event.target.value)].key)}>
        {voices.map((voice, index) => <option key={voice.key} value={index}>{voice.alias || t('admin.speech.voiceNumber', {index: index + 1})}</option>)}
      </select>
    </SettingRow>}
    {catalog && <div className="config-grid" style={hasPreset ? undefined : {display: 'none'}}>
      <label>{t('admin.speech.sampleRate')}<input name="sampleRate" disabled={!hasPreset} type="number" min="1" placeholder={t('admin.automatic')} defaultValue={settings.sampleRate || ''} /></label>
      <label>{t('admin.speech.channels')}<select name="channels" disabled={!hasPreset} defaultValue={settings.channels}>
        <option value="0">{t('admin.automatic')}</option>
        <option value="1">{t('admin.speech.mono')}</option>
        <option value="2">{t('admin.speech.stereo')}</option>
      </select></label>
    </div>}
    {!deepseek && !catalog && <>
      <SettingRow label={t('admin.speech.instructions')} controlId={`${id}-instruction`} className="runtime-setting-field">
        <RoundedTextarea id={`${id}-instruction`} name="instruction" rows={2} defaultValue={settings.instruction} />
      </SettingRow>
      <SettingRow label={t('admin.speech.scale')} controlId={`${id}-cfg`} className="runtime-setting-field">
        <input id={`${id}-cfg`} name="cfgScale" type="number" step="any" min="0" required defaultValue={settings.cfgScale} />
      </SettingRow>
      <IntegerSetting name="seed" label={t('admin.speech.seed')} value={settings.seed} signed />
    </>}
  </>
}
