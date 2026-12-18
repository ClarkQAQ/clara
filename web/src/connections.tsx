import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Check, Clipboard, KeyRound, Pencil, Plus, Terminal } from 'lucide-react'
import { api } from './api'
import { accountIdentity } from './account-identity'
import { sessionPlatforms } from './account-activity'
import { formatAccountTime, shortDateTime } from './account-time'
import { ConfirmAction, Dialog } from './dialog'
import { DisplayError, errorMessage, reasonMessage } from './errors'
import { Switch } from './form-controls'
import { DesktopIcon } from './openai-icons'
import { claraBrandName } from './personal-agent-name'
import { usePreferences } from './preferences'
import type { Account } from './rpc/cloud/v1/accounts_pb'
import type { DesktopDevice, Device, ListDevicesResponse, SSHKey } from './rpc/cloud/v1/workspace_pb'
import { PageHeading, type PageHeadingProps, SettingRow, SettingsDisclosure, SettingsGroup, SettingsTabPanels, StatusLabel } from './settings-components'
import { deviceSettingsTarget } from './settings-route'
import { TooltipButton } from './tooltip'
import './connections.css'

const views = [
  { id: 'ssh', label: 'SSH 连接', add: '添加 SSH 连接' },
  { id: 'keys', label: 'SSH 密钥', add: '创建 SSH 密钥' },
  { id: 'desktop', label: '本地设备' },
] as const

type View = typeof views[number]['id']
type DesktopAction = 'rename-desktop' | 'revoke-desktop'
type Overlay =
  | { kind: 'device' | 'remove-device'; alias: string }
  | { kind: 'device-form'; alias?: string }
  | { kind: 'key' | 'remove-key'; id: string }
  | { kind: 'key-form' }
  | { kind: DesktopAction; device: DesktopDevice }
type DeviceInput = Pick<Device, 'alias' | 'address' | 'username' | 'fingerprint' | 'enabled' | 'keyId' | 'jumpAlias'>
type ConnectionIndex = ReadonlyMap<string, Device>
type Report = (error: unknown) => void

function deviceTestLabel(device: Device) {
  if (!device.keyId) return '需分配密钥'
  if (!device.checkedAt) return '未测试'
  return device.connected ? '测试通过' : '测试失败'
}

function canEnable(device: Device) {
  return device.enabled || !!device.keyId
}

function upstreamRoute(devices: ConnectionIndex, upstream?: string, target?: string) {
  const visited = new Set(target ? [target] : [])
  const aliases: string[] = []
  let alias = upstream
  while (alias && !visited.has(alias)) {
    visited.add(alias)
    aliases.push(alias)
    alias = devices.get(alias)?.jumpAlias
  }
  aliases.reverse()
  return { aliases, cycle: alias }
}

function unavailableUpstream(devices: ConnectionIndex, route: ReturnType<typeof upstreamRoute>) {
  if (route.cycle) return `上游连接「${route.cycle}」存在循环引用。`
  for (const alias of route.aliases) {
    const hop = devices.get(alias)
    if (!hop) return `上游连接「${alias}」已不存在。`
    if (!hop.keyId) return `上游连接「${alias}」需分配密钥。`
    if (!hop.enabled) return `上游连接「${alias}」未启用。`
  }
  return ''
}

function describeProbeFailure(device: Device) {
  const upstream = device.probeFailureAlias || device.jumpAlias
  const upstreamName = upstream ? `上游连接「${upstream}」` : '上游连接'
  const targetName = `「${device.probeFailureAlias || device.alias}」`
  switch (device.probeFailure) {
    case 'jump-auth': return `${upstreamName}的 SSH 登录失败，请检查公钥授权、用户名和主机指纹。`
    case 'forward': return `${upstreamName}无法建立到下一跳的 SSH 转发。`
    case 'target-auth': return `目标${targetName}的 SSH 登录失败，请检查公钥授权、用户名和主机指纹。`
    case 'sftp': return `目标${targetName}已通过 SSH 验证，SFTP 测试失败。`
    case 'configuration': return `连接${targetName}的配置不可用，请检查密钥和启用状态。`
    default: return ''
  }
}

function addressParts(address: string) {
  const separator = address.lastIndexOf(':')
  if (separator < 0) return { host: address, port: '22' }
  return { host: address.slice(0, separator).replace(/^\[|\]$/g, ''), port: address.slice(separator + 1) }
}

function CopyPublicKey({ value, report, iconOnly }: { value: SSHKey; report: Report; iconOnly?: boolean }) {
  const [copied, setCopied] = useState(false)
  const label = copied ? '已复制公钥' : '复制公钥'
  const icon = copied ? <Check /> : <Clipboard />

  async function copy() {
    try {
      await navigator.clipboard.writeText(value.publicKey)
      setCopied(true)
    } catch (reason) {
      report(reason)
    }
  }

  if (iconOnly) return <TooltipButton label={label} className="icon" onClick={() => void copy()}>{icon}</TooltipButton>
  return <button type="button" className="chip" onClick={() => void copy()}>{icon}{label}</button>
}

function PublicKey({ value, report }: { value: SSHKey; report: Report }) {
  return <div className="connection-public-key">
    <code>{value.publicKey}</code>
    <CopyPublicKey value={value} report={report} />
  </div>
}

function DeviceForm({ device, keys, devices, busy, close, save, report }: {
  device?: Device; keys: SSHKey[]; devices: ConnectionIndex; busy: boolean
  close: () => void; save: (input: DeviceInput) => Promise<void>; report: Report
}) {
  const aliasInput = useRef<HTMLInputElement>(null)
  const hostInput = useRef<HTMLInputElement>(null)
  const [keyId, setKeyId] = useState(device?.keyId || keys[0]?.id || '')
  const [jumpAlias, setJumpAlias] = useState(device?.jumpAlias || '')
  const [issue, setIssue] = useState('')
  const selectedKey = keys.find(key => key.id === keyId)
  const { host, port } = addressParts(device?.address ?? '')
  const jumps = Array.from(devices.values()).filter(item => !upstreamRoute(devices, item.alias, device?.alias).cycle)
  const jumpIssue = unavailableUpstream(devices, upstreamRoute(devices, jumpAlias, device?.alias))

  return <Dialog title={device ? '编辑 SSH 连接' : '添加 SSH 连接'} className="connection-dialog"
    close={close} closeDisabled={busy} initialFocus={device ? hostInput : aliasInput}>
    <form className="work-form connection-form" onSubmit={event => {
      event.preventDefault()
      if (!selectedKey || busy) return
      const fields = new FormData(event.currentTarget)
      const read = (field: string) => String(fields.get(field) ?? '').trim()
      const alias = read('alias')
      if (!device && devices.has(alias)) {
        setIssue('这个别名已被其他连接使用。')
        return
      }
      const hostname = read('host').replace(/^\[|\]$/g, '')
      const address = `${hostname.includes(':') ? `[${hostname}]` : hostname}:${Number(read('port'))}`
      setIssue('')
      void save({
        alias, address, username: read('username'), fingerprint: read('fingerprint'),
        keyId, jumpAlias, enabled: fields.has('enabled'),
      }).then(close).catch(reason => setIssue(errorMessage(reason)))
    }}>
      <fieldset disabled={busy}>
        <div className="connection-form-group">
          <label>别名<input ref={aliasInput} name="alias" defaultValue={device?.alias} readOnly={!!device}
            pattern="[a-z0-9][a-z0-9\-]{0,62}" maxLength={63} placeholder="dev" required /></label>
          <div className="connection-address-fields">
            <label>主机<input ref={hostInput} name="host" defaultValue={host} placeholder="host.example.com" required /></label>
            <label>端口<input name="port" type="number" min={1} max={65535} step={1} defaultValue={port} required /></label>
          </div>
          <label>SSH 用户<input name="username" defaultValue={device?.username} maxLength={128} autoComplete="off" required /></label>
          <label>服务器主机指纹<input name="fingerprint" defaultValue={device?.fingerprint} placeholder="SHA256:…" /></label>
        </div>
        <div className="connection-form-group">
          <label>账户 SSH 密钥<select name="key" value={keyId} onChange={event => setKeyId(event.target.value)} required>
            <option value="" disabled>{keys.length ? '选择账户密钥' : '请先创建 SSH 密钥'}</option>
            {keys.map(key => <option key={key.id} value={key.id}>{key.name}</option>)}
          </select></label>
          {selectedKey && <SettingsDisclosure title="查看所选公钥" key={selectedKey.id}>
            <PublicKey value={selectedKey} report={report} />
          </SettingsDisclosure>}
        </div>
        <div className="connection-form-group">
          <label>上游 SSH 连接<select name="jump" value={jumpAlias} onChange={event => setJumpAlias(event.target.value)}>
            <option value="">直接连接</option>
            {jumps.map(jump => <option key={jump.alias} value={jump.alias}>
              {jump.alias}{!jump.keyId ? '（需分配密钥）' : !jump.enabled ? '（未启用）' : ''}
            </option>)}
          </select></label>
          {jumpIssue && <p className="connection-upstream-issue" role="status">{jumpIssue}</p>}
          <div className="connection-access">
            <Switch label="启用" name="enabled" defaultChecked={device?.enabled ?? false} />
          </div>
        </div>
      </fieldset>
      {issue && <p className="connection-error" role="alert">{issue}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy || !selectedKey}>{busy ? '保存中…' : '保存'}</button>
      </div>
    </form>
  </Dialog>
}

function ConnectionNameForm({ desktopName, busy, close, save }: {
  desktopName?: string; busy: boolean; close: () => void; save: (name: string) => Promise<void>
}) {
  const field = useRef<HTMLInputElement>(null)
  const [name, setName] = useState(desktopName ?? '')
  const [issue, setIssue] = useState('')
  const rename = desktopName !== undefined
  const value = rename ? name.replace(/[\p{Cc}\p{White_Space}]+/gu, ' ').trim() : name.trim()
  const tooLong = rename && Array.from(value).length > 80
  const disabled = busy || !value || tooLong || value === desktopName
  const error = tooLong ? reasonMessage('desktop_name_invalid') : issue
  return <Dialog title={rename ? '重命名设备' : '创建 SSH 密钥'} className="connection-dialog"
    close={close} closeDisabled={busy} initialFocus={field}>
    <form className="work-form connection-form" onSubmit={event => {
      event.preventDefault()
      if (disabled) return
      setIssue('')
      void save(value).then(close).catch(reason => setIssue(errorMessage(reason)))
    }}>
      <label>{rename ? '设备名称' : '密钥名称'}<input ref={field} value={name}
        onChange={event => { setName(event.target.value); setIssue('') }}
        maxLength={rename ? undefined : 240} placeholder={rename ? undefined : '例如家用设备'}
        aria-invalid={tooLong || undefined} required disabled={busy} /></label>
      {error && <p className="connection-error" role="alert">{error}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={disabled}>{rename ? '保存' : '创建'}{busy && '中…'}</button>
      </div>
    </form>
  </Dialog>
}

type ConnectionClient = Pick<typeof api, 'listDevices' | 'putDevice' | 'setDeviceEnabled' | 'deleteDevice'
  | 'probeDevice' | 'createSSHKey' | 'deleteSSHKey' | 'renameDesktopDevice' | 'setDesktopDeviceEnabled' | 'revokeSession'>

export function connectionClient(accountId?: string): ConnectionClient {
  if (accountId === undefined) return api
  return {
    listDevices: (_, options) => api.adminListDevices({accountId}, options),
    putDevice: ({device, createOnly}) => api.adminPutDevice({accountId, device, createOnly}),
    setDeviceEnabled: ({alias, enabled}) => api.adminSetDeviceEnabled({accountId, alias, enabled}),
    deleteDevice: ({alias}) => api.adminDeleteDevice({accountId, alias}),
    probeDevice: ({alias}) => api.adminProbeDevice({accountId, alias}),
    createSSHKey: ({name}) => api.adminCreateSSHKey({accountId, name}),
    deleteSSHKey: ({id}) => api.adminDeleteSSHKey({accountId, id}),
    renameDesktopDevice: ({id, name}) => api.adminRenameDesktopDevice({accountId, id, name}),
    setDesktopDeviceEnabled: ({id, enabled}) => api.adminSetDesktopDeviceEnabled({accountId, id, enabled}),
    revokeSession: ({id}) => api.adminRevokeDesktopDevice({accountId, sessionId: id}),
  }
}

function useConnections(accountId?: string) {
  const client = useMemo(() => connectionClient(accountId), [accountId])
  const request = useRef<AbortController>(undefined)
  const changing = useRef(false)
  const [snapshot, setSnapshot] = useState<ListDevicesResponse>()
  const [issue, setIssue] = useState('')
  const [loading, setLoading] = useState(true)
  const [operation, setOperation] = useState('')

  const read = useCallback(async (quiet = false) => {
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    if (!quiet) {
      setLoading(true)
      setIssue('')
    }
    try {
      const list = await client.listDevices({}, { signal: controller.signal })
      if (controller.signal.aborted || (quiet && changing.current)) return
      setSnapshot(list)
      setIssue('')
    } catch (reason) {
      if (!controller.signal.aborted) setIssue(errorMessage(reason))
    } finally {
      if (!controller.signal.aborted) setLoading(false)
    }
  }, [client])

  useEffect(() => {
    let stopped = false
    let timer: ReturnType<typeof setTimeout>
    async function refresh(quiet = false) {
      if (!changing.current) await read(quiet)
      if (!stopped) timer = setTimeout(() => void refresh(true), 5000)
    }
    void refresh()
    return () => {
      stopped = true
      request.current?.abort()
      clearTimeout(timer)
    }
  }, [read])

  async function change(label: string, mutate: () => Promise<unknown>) {
    if (changing.current) return
    changing.current = true
    setOperation(label)
    try {
      await mutate()
      if (!request.current?.signal.aborted) await read()
    } finally {
      changing.current = false
      setOperation('')
    }
  }

  async function toggle(item: Device | DesktopDevice, enabled: boolean) {
    if (changing.current || !snapshot) return
    try {
      if ('alias' in item) {
        setSnapshot({ ...snapshot, devices: snapshot.devices.map(device => device.alias === item.alias ? { ...device, enabled } : device) })
        await change('access', () => client.setDeviceEnabled({ alias: item.alias, enabled }))
      } else {
        setSnapshot({ ...snapshot, desktopDevices: snapshot.desktopDevices.map(device => device.id === item.id ? { ...device, enabled } : device) })
        await change('access', () => client.setDesktopDeviceEnabled({ id: item.id, enabled }))
      }
    } catch (reason) {
      setSnapshot(snapshot)
      throw reason
    }
  }

  return {client, snapshot, issue, loading, operation, read, change, toggle}
}

export function AgentConnections() {
  const {snapshot, issue, read} = useConnections()
  if (issue) return <div className="connections-feedback" role="alert">
    <p>{issue}</p><button type="button" className="chip" onClick={() => void read()}>重新读取</button>
  </div>
  if (!snapshot) return <p className="connections-feedback" role="status">正在读取连接…</p>
  return <AgentConnectionList snapshot={snapshot} />
}

export function AgentConnectionList({snapshot}: {snapshot: ListDevicesResponse}) {
  return <>
    <section><h3>本地设备</h3>
      {!snapshot.desktopDevices.length && <p className="subtle">暂无本地设备</p>}
      {snapshot.desktopDevices.map(item => <div key={item.id} className="profile-device">
        <span data-connected={item.online && item.enabled}><DesktopIcon /></span>
        <div>{item.name}<small>{!item.enabled && '未启用 · '}{item.online ? '在线' : '离线'}</small></div>
      </div>)}
    </section>
    {snapshot.sshEnabled && <section><h3>SSH 连接</h3>
      {!snapshot.devices.length && <p className="subtle">暂无 SSH 连接</p>}
      {snapshot.devices.map(device => <div key={device.alias} className="profile-device">
        <span data-connected={!!device.keyId && device.connected && device.enabled}><DesktopIcon /></span>
        <div>{device.alias}<small>{!device.enabled && '未启用 · '}{deviceTestLabel(device)}</small></div>
      </div>)}
    </section>}
  </>
}

export function DesktopDeviceRow({device, blocked, toggle, open}: {
  device: DesktopDevice; blocked: boolean; toggle: (enabled: boolean) => void
  open: (kind: DesktopAction, button: HTMLButtonElement) => void
}) {
  const {timezone} = usePreferences()
  const details = [
    sessionPlatforms[device.platform] ?? device.platform,
    device.lastSeenAt ? (device.online ? '连接于 ' : '上次在线 ') + formatAccountTime(device.lastSeenAt, timezone, shortDateTime) : '',
  ].filter(Boolean).join(' · ')
  return <SettingRow className="connection-row" label={
    <span className="connection-desktop" id={'desktop-' + device.id} tabIndex={-1}>
      <span className="connection-icon" aria-hidden="true"><DesktopIcon /></span>
      <span className="connection-name">
        <span className="connection-desktop-title">{device.name}
          <TooltipButton className="icon" label={`重命名 ${device.name}`} tooltip="重命名" side="above" disabled={blocked}
            onClick={event => open('rename-desktop', event.currentTarget)}><Pencil /></TooltipButton>
        </span>
        {details && <small>{details}</small>}
      </span>
    </span>
  }>
    <StatusLabel tone={device.online ? 'success' : 'neutral'}>{device.online ? '在线' : '离线'}</StatusLabel>
    <Switch label="启用" aria-label={`启用 ${device.name}`} checked={device.enabled} disabled={blocked}
      onChange={event => toggle(event.target.checked)} />
    <button type="button" className="chip danger" disabled={blocked} aria-label={`撤销授权 ${device.name}`}
      onClick={event => open('revoke-desktop', event.currentTarget)}>撤销授权</button>
  </SettingRow>
}

type ConnectionsProps = {report: Report} & (
  | {heading: PageHeadingProps; admin?: never}
  | {heading?: never; admin: {account: Account; close: () => void}}
)

export function Connections({report, heading, admin}: ConnectionsProps) {
  const {timezone} = usePreferences()
  const add = useRef<HTMLButtonElement>(null)
  const opener = useRef<HTMLButtonElement>(null)
  const [target, setTarget] = useState(() => admin ? undefined : deviceSettingsTarget(location.search))
  const [selectedView, setView] = useState<View>(target?.kind ?? 'ssh')
  const [overlay, setOverlay] = useState<Overlay>()
  const {client, snapshot, issue, loading, operation, read, change, toggle} = useConnections(admin?.account.id)
  const showSSH = !!admin || !!snapshot?.sshEnabled
  const view = showSSH ? selectedView : 'desktop'
  useEffect(() => {
    if (!snapshot || !target) return
    const label = document.getElementById(target.kind + '-' + target.id)
    if (label) {
      label.focus({preventScroll: true})
      label.scrollIntoView({block: 'center'})
    } else {
      report(new DisplayError('引用的设备已不存在或无法访问。'))
    }
    setTarget(undefined)
  }, [snapshot, target, report])
  const probeUnavailable = admin?.account.disabled ? '账号已停用' : snapshot && !snapshot.sshEnabled ? 'SSH 已关闭' : ''
  useEffect(() => {
    if (snapshot && !showSSH && selectedView !== 'desktop') {
      setView('desktop')
      setOverlay(value => value && 'device' in value ? value : undefined)
    }
  }, [snapshot, showSSH, selectedView])
  const devices = snapshot?.devices ?? []
  const deviceIndex = new Map(devices.map(item => [item.alias, item]))
  const keys = snapshot?.sshKeys ?? []
  const current = views.find(item => item.id === view)!
  const device = overlay && 'alias' in overlay && overlay.alias ? deviceIndex.get(overlay.alias) : undefined
  const key = overlay && 'id' in overlay ? keys.find(item => item.id === overlay.id) : undefined
  const deviceKey = device && keys.find(item => item.id === device.keyId)
  const route = upstreamRoute(deviceIndex, device?.jumpAlias, device?.alias)
  const upstreamIssue = unavailableUpstream(deviceIndex, route)
  const probeFailure = device && operation !== 'probe' ? describeProbeFailure(device) : ''
  const busy = !!operation || loading
  const blocked = busy || !!issue

  function close() {
    setOverlay(undefined)
    const previous = opener.current
    opener.current = null
    requestAnimationFrame(() => {
      if (previous?.isConnected && !previous.disabled) previous.focus()
      else if (add.current) add.current.focus()
      else document.querySelector<HTMLButtonElement>('.settings-content [role="tab"][aria-selected="true"]')?.focus()
    })
  }

  function addItem() {
    opener.current = add.current
    if (view === 'keys' || !keys.length) {
      setView('keys')
      setOverlay({ kind: 'key-form' })
    } else {
      setOverlay({ kind: 'device-form' })
    }
  }

  const action = 'add' in current && <button ref={add} type="button" className="primary" disabled={blocked} onClick={addItem}>
    <Plus />{snapshot && !keys.length ? '创建 SSH 密钥' : current.add}
  </button>
  const rows = <SettingsGroup title={snapshot && !showSSH ? '本地设备' : undefined}>
    {issue && <div className="connections-feedback" role="alert">
      <p>{issue}</p><button type="button" className="chip" onClick={() => void read()}>重新读取</button>
    </div>}
    {!snapshot && loading && <p className="connections-feedback" role="status">正在读取连接…</p>}
    {snapshot && view === 'desktop' && <>
      {!snapshot.desktopDevices.length && <p className="connection-empty">暂无本地设备</p>}
      {snapshot.desktopDevices.map(item => <DesktopDeviceRow key={item.id} device={item} blocked={blocked}
        toggle={enabled => void toggle(item, enabled).catch(report)}
        open={(kind, button) => {
          opener.current = button
          setOverlay({kind, device: item})
        }} />)}
    </>}
    {snapshot && view === 'keys' && <>
      {!keys.length && <p className="connection-empty">暂无 SSH 密钥</p>}
      {keys.map(item => <SettingRow key={item.id} className="connection-row" label={
        <button type="button" className="connection-row-button" onClick={event => {
          opener.current = event.currentTarget
          setOverlay({ kind: 'key', id: item.id })
        }}>
          <span className="connection-icon" aria-hidden="true"><KeyRound /></span>
          <span className="connection-name">{item.name}<small>{item.fingerprint}</small></span>
        </button>
      }>
        <CopyPublicKey value={item} report={report} iconOnly />
      </SettingRow>)}
    </>}
    {snapshot && view === 'ssh' && <>
      {!devices.length && <p className="connection-empty">暂无 SSH 连接</p>}
      {devices.map(item => <SettingRow key={item.alias} className="connection-row" label={
        <button type="button" className="connection-row-button" id={'ssh-' + item.alias} onClick={event => {
          opener.current = event.currentTarget
          setOverlay({ kind: 'device', alias: item.alias })
        }}>
          <span className="connection-icon" aria-hidden="true"><Terminal /></span>
          <span className="connection-name">{item.alias}<small className="connection-endpoint">
            {item.username}@{item.address}{item.jumpAlias && ` · 经由 ${item.jumpAlias}`}
          </small></span>
        </button>
      }>
        <StatusLabel tone={!item.keyId ? 'warning' : !item.checkedAt ? 'neutral' : item.connected ? 'success' : 'danger'}>
          {deviceTestLabel(item)}
        </StatusLabel>
        <Switch label="启用" aria-label={`启用 ${item.alias}`}
          checked={item.enabled} disabled={blocked || !canEnable(item)} onChange={event => void toggle(item, event.target.checked).catch(report)} />
      </SettingRow>)}
    </>}
  </SettingsGroup>
  const panel = showSSH ? <SettingsTabPanels label="连接类型" tabs={views} active={view} select={setView}>
    {rows}
  </SettingsTabPanels> : rows

  return <>
    {admin ? <Dialog className="account-connections-dialog" title="管理连接" description={accountIdentity(admin.account)}
      close={admin.close} closeDisabled={!!operation} headerActions={action && <div className="settings-page-actions">{action}</div>}>
      {probeUnavailable && <p className="connection-notice" role="status">{probeUnavailable}，无法测试连接</p>}
      {panel}
    </Dialog> : <div className="connections-page">
      <PageHeading {...heading} actions={action} />
      {panel}
    </div>}

    {overlay?.kind === 'rename-desktop' && <ConnectionNameForm desktopName={overlay.device.name} busy={busy} close={close}
      save={name => change('rename-desktop', () => client.renameDesktopDevice({id: overlay.device.id, name}))} />}
    {overlay?.kind === 'revoke-desktop' && <ConfirmAction close={close} action={{
      title: '撤销设备授权',
      description: `「${overlay.device.name}」将退出登录，重新授权后才能再次使用。`,
      label: '撤销授权', danger: true,
      run: () => change('revoke', () => client.revokeSession({id: overlay.device.sessionId})),
    }} />}
    {overlay?.kind === 'device-form' && <DeviceForm device={device} keys={keys} devices={deviceIndex}
      close={close} busy={busy} report={report} save={input => change('save', () => client.putDevice({ device: input, createOnly: !device }))} />}
    {overlay?.kind === 'device' && device && <Dialog title={device.alias} className="connection-dialog" close={close}
      headerActions={<TooltipButton label="编辑连接" className="icon" disabled={blocked}
        onClick={() => setOverlay({ kind: 'device-form', alias: device.alias })}><Pencil /></TooltipButton>}>
      <dl className="connection-detail">
        <div><dt>主机</dt><dd>{addressParts(device.address).host}</dd></div>
        <div><dt>端口</dt><dd>{addressParts(device.address).port}</dd></div>
        <div><dt>SSH 用户</dt><dd>{device.username}</dd></div>
        <div><dt>服务器主机指纹</dt><dd>{device.fingerprint || '未记录'}</dd></div>
        <div><dt>账户 SSH 密钥</dt><dd>{deviceKey?.name ?? '需分配密钥'}</dd></div>
        <div><dt>连接链路</dt><dd>{[claraBrandName, ...route.aliases, device.alias].join(' → ')}
          {upstreamIssue && <small className="connection-upstream-issue">{upstreamIssue}</small>}</dd></div>
        <div><dt>最近测试</dt><dd role="status">{operation === 'probe' ? '测试中…' : deviceTestLabel(device)}
          {!!device.keyId && !!device.checkedAt && <small>{formatAccountTime(device.checkedAt, timezone, shortDateTime)}</small>}</dd></div>
      </dl>
      {!device.keyId && <p className="connections-feedback">请在编辑连接时分配账户 SSH 密钥，并将对应公钥添加到远程设备。</p>}
      {probeFailure && <p className="connection-error" role="status">{probeFailure}</p>}
      <div className="connection-access">
        <Switch label="启用" checked={device.enabled}
          disabled={blocked || !canEnable(device)} onChange={event => void toggle(device, event.target.checked).catch(report)} />
      </div>
      <div className="dialog-actions connection-detail-actions">
        <button type="button" className="plain danger" disabled={blocked} onClick={() => setOverlay({ kind: 'remove-device', alias: device.alias })}>删除连接</button>
        <button type="button" className="chip" disabled={blocked || !!probeUnavailable || !device.keyId} onClick={() => {
          void change('probe', () => client.probeDevice({ alias: device.alias })).catch(report)
        }}>{operation === 'probe' ? '测试中…' : '测试连接'}</button>
      </div>
    </Dialog>}
    {overlay?.kind === 'remove-device' && device && <ConfirmAction close={close} action={{
      title: '删除 SSH 连接',
      description: <>确定删除「{device.alias}」？{devices.some(item => item.jumpAlias === device.alias) && '请先解除它与其他连接的上游关联。'}</>, label: '删除', danger: true,
      run: () => change('remove', () => client.deleteDevice({ alias: device.alias })),
    }} />}

    {overlay?.kind === 'key-form' && <ConnectionNameForm busy={busy} close={close}
      save={name => change('create-key', () => client.createSSHKey({ name }))} />}
    {overlay?.kind === 'key' && key && <Dialog title={key.name} className="connection-dialog" close={close}>
      <dl className="connection-detail">
        <div><dt>公钥指纹</dt><dd>{key.fingerprint}</dd></div>
        <div><dt>创建时间</dt><dd>{formatAccountTime(key.createdAt, timezone, shortDateTime)}</dd></div>
      </dl>
      <PublicKey value={key} report={report} />
      <div className="dialog-actions connection-detail-actions">
        <button type="button" className="plain danger" disabled={blocked} onClick={() => setOverlay({ kind: 'remove-key', id: key.id })}>删除密钥</button>
      </div>
    </Dialog>}
    {overlay?.kind === 'remove-key' && key && <ConfirmAction close={close} action={{
      title: '删除 SSH 密钥',
      description: <>确定删除「{key.name}」？{devices.some(device => device.keyId === key.id) && '请先解除它与现有连接的关联。'}{!admin && keys.length === 1 && '删除后将生成新的默认密钥。'}</>,
      label: '删除', danger: true,
      run: () => change('remove', () => client.deleteSSHKey({ id: key.id })),
    }} />}
  </>
}
