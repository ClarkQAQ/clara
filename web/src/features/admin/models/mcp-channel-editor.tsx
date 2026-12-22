import { useEffect, useRef, useState } from 'react'
import type { MCPTool, ToolChannel } from '../../../rpc/cloud/v1/runtime_settings_pb'
import { api } from '../../../shared/api/api'
import { DisplayError, errorMessage } from '../../../shared/errors/errors'
import { Switch } from '../../../shared/ui/form-controls'
import { CredentialLine, type CredentialDraft } from '../../../shared/ui/forms/credential-line'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field } from '../../../shared/ui/forms/form-data'
import { SettingRow, SettingsGroup, StatusLabel } from '../../../shared/ui/forms/settings-components'
import { DownloadIcon, PlusIcon } from '../../../shared/ui/openai-icons'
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
    if (!name) throw new DisplayError('请填写请求头名称')
    if (values.has(name)) throw new DisplayError('请求头名称重复')
    values.set(name, header.value ?? '')
  }
  return Object.fromEntries(values)
}

export function McpChannelEditor({value, currency, close, refresh}: {
  value?: ToolChannel; currency: string; close: () => void; refresh: () => Promise<void>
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
      id: value?.id, revision: value?.revision, kind: 'mcp', provider: 'mcp',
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
        setNotice({message: '连接成功'})
      } else {
        setTools(current => {
          const drafts = new Map(current.map(tool => [tool.name, tool]))
          return items.map(tool => {
            const match = drafts.get(tool.name) ?? saved.get(tool.name)
            return match ? {...tool, enabled: match.enabled, price: match.price} : tool
          })
        })
        setNotice({message: '已拉取 ' + items.length + ' 项工具'})
      }
    } catch (reason) {
      if (!request.signal.aborted) setNotice({message: errorMessage(reason), failed: true})
    } finally {
      if (!request.signal.aborted) setBusy(undefined)
    }
  }

  function update(tool: MCPTool, patch: Partial<MCPTool>) {
    setTools(current => current.map(item => item === tool ? {...item, ...patch} : item))
  }

  return <EditDialog className="model-editor mcp-editor" title={value ? '编辑 MCP 服务' : '新建 MCP 服务'} close={close}
    save={async form => {
      if (busy) throw new DisplayError('请等待连接操作完成')
      await api.putToolChannel({channel: {
        ...connection(form), name: field(form, 'name'), enabled: form.has('enabled'), price: field(form, 'price'), mcpTools: tools,
      }})
      await refresh()
    }}>
    <SettingsGroup className="config-section admin-form-group" title="连接" headingLevel="h3"
      actions={<Switch label="启用服务" name="enabled" defaultChecked={value?.enabled ?? true} />}>
      <div className="config-grid">
        <label>服务名称<input name="name" required defaultValue={value?.name} /></label>
        <label>连接方式<select name="transport" defaultValue={value?.mcpTransport} onChange={invalidate}>
          {['streamable_http', 'sse'].map(type => <option key={type} value={type}>{mcpTransportLabel(type)}</option>)}
        </select></label>
      </div>
      <label>服务地址<input name="endpoint" type="url" required defaultValue={value?.endpoint} onChange={invalidate} /></label>
      {value?.hasSecret && <Switch label="替换已存请求头" checked={replace} onChange={event => {
        invalidate()
        setReplace(event.target.checked)
      }} />}
      {replace && headers.map(header => <CredentialLine key={header.key} kind="请求头" draft={header}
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
        }}><PlusIcon />添加请求头</button>}
        <button type="button" className="chip" disabled={!!busy} onClick={event => void discover('test', event.currentTarget.form!)}>
          {busy === 'test' ? '正在测试…' : '测试连接'}
        </button>
        <button type="button" className="chip" disabled={!!busy} onClick={event => void discover('pull', event.currentTarget.form!)}>
          <DownloadIcon />{busy === 'pull' ? '正在拉取…' : '拉取工具'}
        </button>
      </div>
      {notice && <p className={notice.failed ? 'error' : 'subtle'} role="status">{notice.message}</p>}
    </SettingsGroup>
    <SettingsGroup className="config-section admin-form-group" title="工具与计费" headingLevel="h3">
      <label>默认单价（{currency} / 千次）
        <input inputMode="decimal" required name="price" pattern={pricePattern} defaultValue={value?.price ?? '0'} />
      </label>
      {(tools.length > 0 || removed.length > 0) && <div className="mcp-tools">
        {tools.map(tool => <SettingRow key={tool.name} label={<>{tool.name}
          {!saved.has(tool.name) && <StatusLabel tone="success">新增</StatusLabel>}</>} description={tool.description || undefined}>
          <input aria-label={tool.name + ' 独立单价'} inputMode="decimal" pattern={pricePattern} placeholder="继承"
            value={tool.price} onChange={event => update(tool, {price: event.target.value})} />
          <Switch label={'启用 ' + tool.name} visuallyHiddenLabel checked={tool.enabled}
            onChange={event => update(tool, {enabled: event.target.checked})} />
        </SettingRow>)}
        {removed.map(tool => <SettingRow key={tool.name} label={tool.name}><StatusLabel tone="neutral">已下架</StatusLabel></SettingRow>)}
      </div>}
    </SettingsGroup>
  </EditDialog>
}
