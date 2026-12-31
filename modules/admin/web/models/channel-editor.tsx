import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useRef, useState } from 'react'
import type { DiscoverChannelModelsResponse, ModelChannel } from '../../../../web/src/rpc/cloud/v1/models_pb'
import { api } from '../../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { DisplayError, isFormError } from '../../../../web/src/shared/errors/errors'
import { ChipSelect, RoundedTextarea, Switch } from '../../../../web/src/shared/ui/form-controls'
import { CredentialLine, type CredentialDraft } from '../../../../web/src/shared/ui/forms/credential-line'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { SettingsDisclosure, SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { DownloadIcon, PlusIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { channelCredentials, channelModels, needsCodexLogin, type ChannelKeyDraft } from './admin-channel-values'
import { ProcessingLimits, scopeOverrides } from './processing-limits'
import { ChannelModelPicker } from './channel-model-picker'
import { codexKind, CodexLoginDialog, discardCodexLogin, useCodexLoginCleanup } from './codex-login'
import { channelModelLimit, pageSize, rowID } from './routing-options'

export const protocols=[['responses','Responses'],['completions','Chat Completions']] as const
const protocolOptions=protocols.map(([value,label])=>({value,label}))

export function ChannelEditor({value, defaults, close, refresh}: {value?: ModelChannel; defaults: Record<string, bigint>; close: () => void; refresh: () => Promise<void>}) {
  const [kind, setKind] = useState(value?.kind ?? '')
  const codex = kind === codexKind
  const scope = codex ? 'codex' : 'channel'
  const nameInput = useRef<HTMLInputElement>(null)
  const [keys, setKeys] = useState<ChannelKeyDraft[]>(() =>
    (value?.keys ?? []).map(({id, name, enabled, hasSecret, accountId, reauthRequired}) =>
      ({row: rowID(), id, name, enabled, stored: true, hasSecret, accountId, reauthRequired})))
  const [authorizing, setAuthorizing] = useState<ChannelKeyDraft | 'new'>()
  const drafts = useRef(new Set<string>())
  const [headers, setHeaders] = useState<(CredentialDraft & {row: string})[]>(() =>
    (value?.headers ?? []).map(header => ({row: rowID(), name: header.name, stored: true})))
  const [parameters, setParameters] = useState(!value?.hasParameters)
  const needsValues = value && ((!codex && value.keys.some(key => key.hasSecret)) || value.headers.length > 0)
  const credentials = usePanel(async signal => {
    if (!needsValues) return
    const stored = await api.revealModelChannelValues({channelId: value.id}, {signal})
    if ((!codex && value.keys.some(key => key.hasSecret && !Object.hasOwn(stored.keys, key.id))) ||
        value.headers.some(header => !Object.hasOwn(stored.headers, header.name))) {
      throw new DisplayError(() => t('admin.channel.missingCredentials'))
    }
    return stored
  })
  const status = credentials.busy ? t('common.loading') : credentials.error
  const [selection, setSelection] = useState(() => channelModels(
    value?.models ?? [], value?.protocols ?? ['responses'], value?.modelProtocols?.overrides))
  const {models, protocols: selectedProtocols, modelProtocols: {overrides}} = selection
  const selectedModels = new Set(models)
  const removedKey = value && keys.filter(key => key.stored).length < value.keys.length
  const removedModel = value?.models.some(model => !selectedModels.has(model))
  const removalNotice = <small role="status">{t('admin.channel.removeWarning')}</small>
  const [manual, setManual] = useState('')
  const modelId = manual.trim()
  const duplicate = selectedModels.has(modelId)
  const full = models.length >= channelModelLimit
  const [catalog, setCatalog] = useState<DiscoverChannelModelsResponse>()
  const [catalogError, setCatalogError] = useErrorMessage()
  const report = useErrorReporter()
  const [loading, setLoading] = useState(false)
  const pending = useRef<AbortController>(null)
  useEffect(() => () => pending.current?.abort(), [])
  useCodexLoginCleanup(() => drafts.current.forEach(discardCodexLogin))

  function discardKey(key: ChannelKeyDraft) {
    if (key.oauthDraft && drafts.current.delete(key.oauthDraft)) discardCodexLogin(key.oauthDraft)
  }

  function changeKey(key: ChannelKeyDraft, change?: Partial<ChannelKeyDraft>) {
    invalidateDiscovery()
    if (!change || change.oauthDraft) discardKey(key)
    setKeys(change ? keys.map(item => item === key ? {...item, ...change} : item) : keys.filter(item => item !== key))
  }

  function invalidateDiscovery() {
    pending.current?.abort()
    setLoading(false)
    setCatalog(undefined)
    setCatalogError(undefined)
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
      id: value?.id, kind, name: field(data, 'name'), endpoint: field(data, 'endpoint'), enabled: data.has('enabled'),
      ...selection, ...channelCredentials(keys, headers), limitOverrides: scopeOverrides(data, scope),
      parametersJson: parameters ? field(data, 'parameters') : undefined,
    }
  }

  async function discover(form: HTMLFormElement | null) {
    if (!form || loading) return
    const request = new AbortController()
    pending.current = request
    setLoading(true)
    setCatalogError(undefined)
    try {
      const channel = draft(new FormData(form))
      if (!codex && !channel.endpoint) throw new DisplayError(() => t('admin.channel.apiRequired'))
      const result = await api.discoverChannelModels({channel, limit: pageSize}, {signal: request.signal})
      if (request.signal.aborted) return
      if (result.total) setCatalog(result)
      else setCatalogError(new DisplayError(() => t('admin.channel.noUpstreams')))
    } catch (reason) {
      if (!request.signal.aborted) {
        if (isFormError(reason)) setCatalogError(reason)
        else report(reason)
      }
    } finally {
      if (!request.signal.aborted) setLoading(false)
    }
  }

  return <>
    <EditDialog className="model-editor" title={value ? t('admin.channel.edit') : t('admin.channel.new')} close={close} save={async data => {
      if (!selectedProtocols.length) throw new DisplayError(() => t('admin.channel.protocolRequired'))
      if (!models.length) throw new DisplayError(() => t('admin.channel.modelRequired'))
      await api.putModelChannel({channel: draft(data)})
      drafts.current.clear()
      await refresh()
    }}>
      <SettingsGroup className="config-section admin-form-group" title={t('admin.connection')} headingLevel="h3"
        actions={<Switch label={t('admin.channel.enable')} name="enabled" defaultChecked={value?.enabled ?? true} />}>
        <div className="config-grid">
          <label>{t('admin.channel.name')}<input ref={nameInput} name="name" required maxLength={120} defaultValue={value?.name} /></label>
          <label>{t('admin.channel.kind')}<select value={kind} disabled={!!value} onChange={event => {
            keys.forEach(discardKey)
            setKeys([])
            setHeaders([])
            setKind(event.target.value)
            changeModels(models, ['responses'])
          }}>
            <option value="">{t('admin.channel.key')}</option>
            <option value={codexKind}>{t('admin.codex.subscription')}</option>
          </select></label>
        </div>
        {!codex && <>
          <label>{t('admin.channel.api')}<input name="endpoint" type="url" required defaultValue={value?.endpoint}
            placeholder="https://upstream.example/v1" onChange={invalidateDiscovery} /></label>
          <ChipSelect label={t('admin.channel.protocol')} options={protocolOptions} value={selectedProtocols} change={next => changeModels(models, next)} />
        </>}
      </SettingsGroup>
      {credentials.error && <div className="panel-actions" role="alert">
        {t('admin.channel.loadError')}<button type="button" className="chip" onClick={() => void credentials.refresh()}>{t('common.retry')}</button>
      </div>}
      <SettingsGroup className="config-section admin-form-group" headingLevel="h3"
        title={codex ? t('admin.codex.accounts', {count: keys.length}) : t('admin.channel.keys', {count: keys.length})} actions={
        <TooltipButton className="icon" label={codex ? t('admin.codex.authorize') : t('admin.channel.addKey')} onClick={() => {
          invalidateDiscovery()
          if (codex) return setAuthorizing('new')
          setKeys([...keys, {id: '', name: '', stored: false, hasSecret: false, enabled: true, row: rowID()}])
        }}><PlusIcon /></TooltipButton>
      }>
        {keys.map(key => codex ? <div className="credential-line codex-credential" key={key.row}>
          <input aria-label={t('admin.codex.name')} placeholder={t('admin.codex.name')} required maxLength={120}
            value={key.name} onChange={event => changeKey(key, {name: event.target.value})} />
          <div className="credential-value">
            {needsCodexLogin(key)
              ? <StatusLabel tone="warning">{t('admin.codex.required')}</StatusLabel>
              : <StatusLabel tone="success">{t('admin.codex.authorized')}</StatusLabel>}
            <small>{key.accountId}</small>
          </div>
          <div className="credential-actions">
            <Switch label={t('shared.enable', {label: key.name || key.accountId || ''})} visuallyHiddenLabel checked={key.enabled}
              onChange={event => changeKey(key, {enabled: event.target.checked})} />
            <button type="button" className="chip" onClick={() => setAuthorizing(key)}>{t('admin.codex.reauthorize')}</button>
            <TooltipButton className="icon danger" label={t('shared.removeItem', {label: key.name || key.accountId || ''})}
              onClick={() => changeKey(key)}><TrashIcon /></TooltipButton>
          </div>
        </div> : <CredentialLine key={key.row} kind="key" draft={key}
          storedValue={key.hasSecret ? credentials.data?.keys[key.id] : undefined} status={key.hasSecret ? status : undefined}
          change={next => changeKey(key, next)} remove={() => changeKey(key)} />)}
        {removedKey && !removedModel && removalNotice}
      </SettingsGroup>
      <SettingsDisclosure key={kind} title={t('admin.channel.custom')} open={headers.length > 0 || !!value?.hasParameters || undefined}>
        <div className="config-advanced-fields">
          <button type="button" className="chip" onClick={() => {
            invalidateDiscovery()
            setHeaders([...headers, {name: '', stored: false, row: rowID()}])
          }}><PlusIcon aria-hidden="true" />{t('admin.channel.addHeader')}</button>
          {headers.map(header => <CredentialLine key={header.row} kind="header" draft={header}
            storedValue={header.stored ? credentials.data?.headers[header.name] : undefined} status={header.stored ? status : undefined}
            change={next => {
              invalidateDiscovery()
              setHeaders(headers.map(item => item === header ? {...item, ...next} : item))
            }}
            remove={() => {
              invalidateDiscovery()
              setHeaders(headers.filter(item => item !== header))
            }} />)}
          {value?.hasParameters && <Switch label={t('admin.channel.replaceParams')} checked={parameters} onChange={event => setParameters(event.target.checked)} />}
          {parameters && <label>{t('admin.channel.params')}<RoundedTextarea name="parameters" rows={3} spellCheck={false} placeholder={'{"temperature": 0.7}'} /></label>}
        </div>
      </SettingsDisclosure>
      <SettingsGroup className="config-section admin-form-group" title={t('admin.channel.models', {count: models.length})} headingLevel="h3" actions={
        <button type="button" className="chip" disabled={loading || full} onClick={event => void discover(event.currentTarget.form)}>
          <DownloadIcon aria-hidden="true" />{loading ? t('admin.channel.fetching') : codex ? t('admin.codex.catalog') : t('admin.channel.fetchModels')}
        </button>
      }>
        {catalogError && <p className="error" role="alert">{catalogError}</p>}
        {removedModel && removalNotice}
        <div className="channel-model-add">
          <input aria-label={t('admin.logs.modelId')} placeholder={t('admin.channel.modelId')} spellCheck={false} autoComplete="off" maxLength={255}
            value={manual} onChange={event => setManual(event.target.value)} onKeyDown={event => {
              if (event.key !== 'Enter' || event.nativeEvent.isComposing) return
              event.preventDefault()
              addManual()
            }} />
          <button type="button" className="chip" disabled={!modelId || duplicate || full} onClick={addManual}>
            <PlusIcon aria-hidden="true" />{t('common.add')}
          </button>
        </div>
        {duplicate && <span role="status" className="subtle">{t('admin.channel.duplicateModel')}</span>}
        {full && <span role="status" className="subtle">{t('admin.channel.maxModels', {count: channelModelLimit})}</span>}
        {models.length > 0 && <ul className="channel-model-list" aria-label={t('admin.channel.upstreams')}>
          {models.map(id => <li key={id}>
            <span>{id}</span>
            {selectedProtocols.length > 1 ?
              <select aria-label={t('admin.channel.outbound', {name: id})} value={Object.hasOwn(overrides, id) ? overrides[id] : ''}
                onChange={event => changeModels(models, selectedProtocols, {...overrides, [id]: event.target.value})}>
                <option value="">{t('admin.channel.inherit')}</option>
                {protocolOptions.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
              </select> :
              <span className="subtle">{protocolOptions.find(option => option.value === selectedProtocols[0])?.label}</span>}
            <TooltipButton className="icon danger" label={t('admin.channel.removeModel', {name: id})}
              onClick={() => changeModels(models.filter(model => model !== id))}><TrashIcon /></TooltipButton>
          </li>)}
        </ul>}
      </SettingsGroup>
      <ProcessingLimits key={scope} scope={scope} defaults={defaults} overrides={value?.limitOverrides} />
    </EditDialog>
    {authorizing && <CodexLoginDialog limits={() => scopeOverrides(new FormData(nameInput.current!.form!), scope)} close={() => setAuthorizing(undefined)} authorized={login => {
      drafts.current.add(login.draftId)
      const authorization = {oauthDraft: login.draftId, accountId: login.accountId, reauthRequired: false}
      if (authorizing === 'new') {
        setKeys([...keys, {id: '', name: '', stored: false, hasSecret: false, enabled: true, row: rowID(), ...authorization}])
      } else {
        changeKey(authorizing, authorization)
      }
      setAuthorizing(undefined)
    }} />}
    {catalog && <ChannelModelPicker catalog={catalog} excluded={models} close={() => setCatalog(undefined)}
      add={selected => {
        if (selected.has(modelId)) setManual('')
        changeModels([...models, ...selected])
      }} />}
  </>
}
