import { useEffect, useRef, useState } from 'react'
import type { DiscoverChannelModelsResponse, ModelChannel } from '../../../rpc/cloud/v1/models_pb'
import { api } from '../../../shared/api/api'
import { useErrorReporter } from '../../../shared/errors/error-provider'
import { DisplayError, isFormError } from '../../../shared/errors/errors'
import { ChipSelect, RoundedTextarea, Switch } from '../../../shared/ui/form-controls'
import { CredentialLine, type CredentialDraft } from '../../../shared/ui/forms/credential-line'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field } from '../../../shared/ui/forms/form-data'
import { message, usePanel } from '../../../shared/ui/forms/panels'
import { SettingsDisclosure, SettingsGroup } from '../../../shared/ui/forms/settings-components'
import { DownloadIcon, PlusIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { TooltipButton } from '../../../shared/ui/tooltip'
import { channelCredentials, channelModels } from './admin-channel-values'
import { ChannelModelPicker } from './channel-model-picker'
import { channelModelLimit, pageSize, rowID } from './routing-options'

export const protocols=[['responses','Responses'],['completions','Chat Completions']] as const
const protocolOptions=protocols.map(([value,label])=>({value,label}))

export function ChannelEditor({value, close, refresh}: {value?: ModelChannel; close: () => void; refresh: () => Promise<void>}) {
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
  const selectedModels = new Set(models)
  const removedKey = value && keys.filter(key => key.stored).length < value.keys.length
  const removedModel = value?.models.some(model => !selectedModels.has(model))
  const removalNotice = <small role="status">保存后将一并移除相关候选上游。没有其他候选的模型将停用。</small>
  const [manual, setManual] = useState('')
  const modelId = manual.trim()
  const duplicate = selectedModels.has(modelId)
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
        {removedKey && !removedModel && removalNotice}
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
        {removedModel && removalNotice}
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
