import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useRef, useState } from 'react'
import type { MCPTool, ToolChannel } from '../../../../web/src/rpc/cloud/v1/runtime_settings_pb'
import { api } from '../../../../web/src/shared/api/api'
import { DisplayError, errorMessage } from '../../../../web/src/shared/errors/errors'
import { Switch } from '../../../../web/src/shared/ui/form-controls'
import { CredentialLine, type CredentialDraft } from '../../../../web/src/shared/ui/forms/credential-line'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { SettingRow, SettingsGroup, StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { DownloadIcon, PlusIcon } from '../../../../web/src/shared/ui/openai-icons'
import { ProcessingLimits, scopeOverrides } from './processing-limits'
import { pricePattern } from './admin-channel-values'

export function mcpTransportLabel(transport: string) {
  return transport === 'sse' ? 'SSE' : 'Streamable HTTP'
}

type DraftHeader = CredentialDraft & {key: number}
type Action = 'test' | 'pull'

function headerValues(headers: DraftHeader[]) {
  const values = new Map<string, string>()
  for (const header of headers) {
    const name = header.name.trim().toLowerCase()
    if (!name) throw new DisplayError(() => t('admin.mcp.headerRequired'))
    if (values.has(name)) throw new DisplayError(() => t('admin.mcp.duplicateHeader'))
    values.set(name, header.value ?? '')
  }
  return Object.fromEntries(values)
}

export function McpChannelEditor({value, defaults, currency, close, refresh}: {
  value?: ToolChannel; defaults: Record<string, bigint>; currency: string; close: () => void; refresh: () => Promise<void>
}) {
  const [replace, setReplace] = useState(!value?.hasSecret)
  const [headers, setHeaders] = useState<DraftHeader[]>([])
  const nextKey = useRef(0)
  const [tools, setTools] = useState(value?.mcpTools ?? [])
  const [busy, setBusy] = useState<Action>()
  const [notice, setNotice] = useState<{message: string; failed?: boolean}>()
  const pending = useRef<AbortController>(null)
  useEffect(() => () => pending.current?.abort(), [])
  const saved = new Map(value?.mcpTools.map(tool => [tool.name, tool]))
  const names = new Set(tools.map(tool => tool.name))
  const removed = value?.mcpTools.filter(tool => !names.has(tool.name)) ?? []

  function invalidate() {
    pending.current?.abort()
    setBusy(undefined)
    setNotice(undefined)
  }

  function connection(form: FormData) {
    return {
      id: value?.id, revision: value?.revision, kind: 'mcp', provider: 'mcp', limitOverrides: scopeOverrides(form, 'mcp'),
      endpoint: field(form, 'endpoint'), mcpTransport: field(form, 'transport'),
      mcpHeaders: replace ? {values: headerValues(headers)} : undefined,
    }
  }

  async function discover(action: Action, form: HTMLFormElement) {
    const endpoint = form.elements.namedItem('endpoint') as HTMLInputElement
    if (!endpoint.reportValidity()) return
    const request = new AbortController()
    pending.current = request
    setBusy(action)
    setNotice(undefined)
    try {
      const {tools: items} = await api.discoverMCPTools({
        channel: connection(new FormData(form)), testOnly: action === 'test',
      }, {signal: request.signal})
      if (request.signal.aborted) return
      if (action === 'test') {
        setNotice({get message() { return t('admin.mcp.connected') }})
      } else {
        setTools(current => {
          const drafts = new Map(current.map(tool => [tool.name, tool]))
          return items.map(tool => {
            const match = drafts.get(tool.name) ?? saved.get(tool.name)
            return match ? {...tool, enabled: match.enabled, price: match.price} : tool
          })
        })
        setNotice({get message() { return t('admin.mcp.fetched', {count: items.length}) }})
      }
    } catch (reason) {
      if (!request.signal.aborted) setNotice({get message() { return errorMessage(reason) }, failed: true})
    } finally {
      if (!request.signal.aborted) setBusy(undefined)
    }
  }

  function update(tool: MCPTool, patch: Partial<MCPTool>) {
    setTools(current => current.map(item => item === tool ? {...item, ...patch} : item))
  }

  return <EditDialog className="model-editor mcp-editor" title={value ? t('admin.mcp.edit') : t('admin.mcp.new')} close={close}
    save={async form => {
      if (busy) throw new DisplayError(() => t('admin.mcp.wait'))
      await api.putToolChannel({channel: {
        ...connection(form), name: field(form, 'name'), enabled: form.has('enabled'), price: field(form, 'price'), mcpTools: tools,
      }})
      await refresh()
    }}>
    <SettingsGroup className="config-section admin-form-group" title={t('admin.connection')} headingLevel="h3"
      actions={<Switch label={t('admin.mcp.enable')} name="enabled" defaultChecked={value?.enabled ?? true} />}>
      <div className="config-grid">
        <label>{t('admin.mcp.name')}<input name="name" required defaultValue={value?.name} /></label>
        <label>{t('admin.mcp.transport')}<select name="transport" defaultValue={value?.mcpTransport} onChange={invalidate}>
          {['streamable_http', 'sse'].map(type => <option key={type} value={type}>{mcpTransportLabel(type)}</option>)}
        </select></label>
      </div>
      <label>{t('admin.channel.endpoint')}<input name="endpoint" type="url" required defaultValue={value?.endpoint} onChange={invalidate} /></label>
      {value?.hasSecret && <Switch label={t('admin.mcp.replaceHeaders')} checked={replace} onChange={event => {
        invalidate()
        setReplace(event.target.checked)
      }} />}
      {replace && headers.map(header => <CredentialLine key={header.key} kind="header" draft={header}
        change={draft => {
          invalidate()
          setHeaders(headers.map(item => item === header ? {...draft, key: header.key} : item))
        }} remove={() => {
          invalidate()
          setHeaders(headers.filter(item => item !== header))
        }} />)}
      <div className="mcp-actions">
        {replace && <button type="button" className="chip" onClick={() => {
          invalidate()
          setHeaders([...headers, {key: nextKey.current++, name: '', stored: false}])
        }}><PlusIcon />{t('admin.channel.addHeader')}</button>}
        <button type="button" className="chip" disabled={!!busy} onClick={event => void discover('test', event.currentTarget.form!)}>
          {busy === 'test' ? t('admin.mcp.testing') : t('admin.mcp.test')}
        </button>
        <button type="button" className="chip" disabled={!!busy} onClick={event => void discover('pull', event.currentTarget.form!)}>
          <DownloadIcon />{busy === 'pull' ? t('admin.channel.fetching') : t('admin.mcp.fetch')}
        </button>
      </div>
      {notice && <p className={notice.failed ? 'error' : 'subtle'} role="status">{notice.message}</p>}
    </SettingsGroup>
    <ProcessingLimits scope="mcp" defaults={defaults} overrides={value?.limitOverrides} />
    <SettingsGroup className="config-section admin-form-group" title={t('admin.mcp.billing')} headingLevel="h3">
      <label>{t('admin.mcp.defaultPrice', {currency})}
        <input inputMode="decimal" required name="price" pattern={pricePattern} defaultValue={value?.price ?? '0'} />
      </label>
      {(tools.length > 0 || removed.length > 0) && <div className="mcp-tools">
        {tools.map(tool => <SettingRow key={tool.name} label={<>{tool.name}
          {!saved.has(tool.name) && <StatusLabel tone="success">{t('admin.mcp.added')}</StatusLabel>}</>} description={tool.description || undefined}>
          <input aria-label={t('admin.mcp.customPrice', {name: tool.name})} inputMode="decimal" pattern={pricePattern} placeholder={t('admin.mcp.inherit')}
            value={tool.price} onChange={event => update(tool, {price: event.target.value})} />
          <Switch label={t('admin.mcp.enableTool', {name: tool.name})} visuallyHiddenLabel checked={tool.enabled}
            onChange={event => update(tool, {enabled: event.target.checked})} />
        </SettingRow>)}
        {removed.map(tool => <SettingRow key={tool.name} label={tool.name}><StatusLabel tone="neutral">{t('admin.mcp.unpublished')}</StatusLabel></SettingRow>)}
      </div>}
    </SettingsGroup>
  </EditDialog>
}
