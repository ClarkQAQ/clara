import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { Check, Clipboard, KeyRound, Pencil, Plus, Terminal } from 'lucide-react'
import { api } from './api'
import { ConfirmAction, Dialog } from './dialog'
import { errorMessage } from './errors'
import { Switch } from './form-controls'
import type { Device, ListDevicesResponse, SSHKey } from './rpc/clara/v1/workspace_pb'
import { TooltipButton } from './tooltip'
import './connections.css'

const views = [
  { id: 'ssh', label: 'SSH 连接', add: '添加 SSH 连接' },
  { id: 'keys', label: 'SSH 密钥', add: '创建 SSH 密钥' },
] as const

const formatDate = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })

type View = typeof views[number]['id']
type Overlay =
  | { kind: 'device' | 'remove-device'; alias: string }
  | { kind: 'device-form'; alias?: string }
  | { kind: 'key' | 'remove-key'; id: string }
  | { kind: 'key-form' }
type DeviceInput = Pick<Device, 'alias' | 'address' | 'username' | 'fingerprint' | 'enabled' | 'keyId' | 'jumpAlias'>
type ConnectionIndex = ReadonlyMap<string, Device>
type Report = (error: unknown) => void

export function deviceTestLabel(device: Device) {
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
  const fingerprintHint = useId()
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
        <label>别名<input ref={aliasInput} name="alias" defaultValue={device?.alias} readOnly={!!device}
          pattern="[a-z0-9][a-z0-9\-]{0,62}" maxLength={63} placeholder="dev" required /></label>
        <div className="connection-address-fields">
          <label>主机<input ref={hostInput} name="host" defaultValue={host} placeholder="host.example.com" required /></label>
          <label>端口<input name="port" type="number" min={1} max={65535} step={1} defaultValue={port} required /></label>
        </div>
        <label>SSH 用户<input name="username" defaultValue={device?.username} maxLength={128} autoComplete="off" required /></label>
        <div className="connection-fingerprint-field">
          <label>服务器主机指纹<input name="fingerprint" defaultValue={device?.fingerprint} placeholder="SHA256:…"
            aria-describedby={fingerprintHint} /></label>
          <small id={fingerprintHint}>{device?.fingerprint
            ? '留空时沿用当前地址的指纹。地址变更后，首次 SSH 握手时记录。'
            : '可留空，首次 SSH 握手时记录主机指纹。'}</small>
        </div>
        <label>账户 SSH 密钥<select name="key" value={keyId} onChange={event => setKeyId(event.target.value)} required>
          <option value="" disabled>{keys.length ? '选择账户密钥' : '请先创建 SSH 密钥'}</option>
          {keys.map(key => <option key={key.id} value={key.id}>{key.name}</option>)}
        </select></label>
        {selectedKey && <details className="connection-key-preview" key={selectedKey.id}>
          <summary>查看所选公钥</summary>
          <PublicKey value={selectedKey} report={report} />
        </details>}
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
      </fieldset>
      {issue && <p className="connection-error" role="alert">{issue}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy || !selectedKey}>{busy ? '保存中…' : '保存'}</button>
      </div>
    </form>
  </Dialog>
}

function KeyForm({ busy, close, save }: { busy: boolean; close: () => void; save: (name: string) => Promise<void> }) {
  const field = useRef<HTMLInputElement>(null)
  const [name, setName] = useState('')
  const [issue, setIssue] = useState('')
  return <Dialog title="创建 SSH 密钥" className="connection-dialog" close={close} closeDisabled={busy} initialFocus={field}>
    <form className="work-form connection-form" onSubmit={event => {
      event.preventDefault()
      if (!name.trim() || busy) return
      setIssue('')
      void save(name.trim()).then(close).catch(reason => setIssue(errorMessage(reason)))
    }}>
      <label>密钥名称<input ref={field} value={name} onChange={event => setName(event.target.value)}
        maxLength={240} placeholder="例如家用设备" required disabled={busy} /></label>
      {issue && <p className="connection-error" role="alert">{issue}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>取消</button>
        <button className="primary" disabled={busy || !name.trim()}>{busy ? '创建中…' : '创建'}</button>
      </div>
    </form>
  </Dialog>
}

export function Connections({ report }: { report: Report }) {
  const id = useId()
  const add = useRef<HTMLButtonElement>(null)
  const opener = useRef<HTMLButtonElement>(null)
  const tablist = useRef<HTMLDivElement>(null)
  const request = useRef<AbortController>(undefined)
  const changing = useRef(false)
  const [view, setView] = useState<View>('ssh')
  const [snapshot, setSnapshot] = useState<ListDevicesResponse>()
  const [issue, setIssue] = useState('')
  const [loading, setLoading] = useState(true)
  const [operation, setOperation] = useState('')
  const [overlay, setOverlay] = useState<Overlay>()

  const read = useCallback(async () => {
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    setLoading(true)
    setIssue('')
    try {
      const list = await api.listDevices({}, { signal: controller.signal })
      if (!controller.signal.aborted) setSnapshot(list)
    } catch (reason) {
      if (!controller.signal.aborted) setIssue(errorMessage(reason))
    } finally {
      if (!controller.signal.aborted) setLoading(false)
    }
  }, [])

  useEffect(() => {
    void read()
    return () => request.current?.abort()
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
      else add.current?.focus()
    })
  }

  function toggle(item: Device, enabled: boolean) {
    if (changing.current || !snapshot) return
    setSnapshot({ ...snapshot, devices: devices.map(device => device.alias === item.alias ? { ...device, enabled } : device) })
    void change('access', () => api.setDeviceEnabled({ alias: item.alias, enabled })).catch(reason => {
      setSnapshot(snapshot)
      report(reason)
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

  return <div className="connections">
    <div className="segments connections-views" role="tablist" aria-label="连接类型" ref={tablist}>
      {views.map(({ id: value, label }, index) => <button id={`${id}-${value}`} key={value} type="button" role="tab"
        aria-selected={value === view} aria-controls={`${id}-panel`} tabIndex={value === view ? 0 : -1}
        onClick={() => setView(value)} onKeyDown={event => {
          const move = { ArrowRight: (index + 1) % views.length, ArrowLeft: (index + views.length - 1) % views.length, Home: 0, End: views.length - 1 }
          const next = move[event.key as keyof typeof move]
          if (next === undefined) return
          event.preventDefault()
          setView(views[next].id)
          tablist.current?.querySelectorAll('button')[next]?.focus()
        }}>{label}</button>)}
    </div>
    <section id={`${id}-panel`} role="tabpanel" aria-labelledby={`${id}-${view}`}>
      <div className="connections-heading">
        <h2>{current.label}</h2>
        <button ref={add} type="button" className="primary connection-add" disabled={blocked} onClick={addItem}>
          <Plus />{snapshot && !keys.length ? '创建 SSH 密钥' : current.add}
        </button>
      </div>
      {issue && <div className="connections-feedback" role="alert">
        <p>{issue}</p><button type="button" className="chip" onClick={() => void read()}>重新读取</button>
      </div>}
      {!snapshot && loading && <p className="connections-feedback" role="status">正在读取连接…</p>}
      {snapshot && <div className="setting-group connection-list" aria-busy={busy}>
        {view === 'keys' ? <>
          {!keys.length && <p className="connection-empty">创建密钥后，可复制公钥到需要访问的设备。</p>}
          {keys.map(item => <div className="setting-row connection-row connection-key-row" key={item.id}>
            <button type="button" className="connection-row-button" onClick={event => {
              opener.current = event.currentTarget
              setOverlay({ kind: 'key', id: item.id })
            }}>
              <span className="connection-icon"><KeyRound /></span>
              <span className="connection-name">{item.name}<small>{item.fingerprint}</small></span>
            </button>
            <CopyPublicKey value={item} report={report} iconOnly />
          </div>)}
        </> : <>
          {!devices.length && <p className="connection-empty">暂无 SSH 连接{!keys.length && '，请先创建账户密钥'}。</p>}
          {devices.map(item => <div className="setting-row connection-row" key={item.alias}>
            <button type="button" className="connection-row-button" onClick={event => {
              opener.current = event.currentTarget
              setOverlay({ kind: 'device', alias: item.alias })
            }}>
              <span className="connection-icon"><Terminal /></span>
              <span className="connection-name">{item.alias}<small className="connection-endpoint">
                {item.username}@{item.address}{item.jumpAlias && ` · 经由 ${item.jumpAlias}`}
              </small></span>
            </button>
            <span className="connection-result" data-result={item.keyId && item.checkedAt ? (item.connected ? 'passed' : 'failed') : undefined}>
              {deviceTestLabel(item)}
            </span>
            <Switch label="启用" aria-label={`启用 ${item.alias}`}
              checked={item.enabled} disabled={blocked || !canEnable(item)} onChange={event => toggle(item, event.target.checked)} />
          </div>)}
        </>}
      </div>}
    </section>

    {overlay?.kind === 'device-form' && <DeviceForm device={device} keys={keys} devices={deviceIndex}
      close={close} busy={busy} report={report} save={input => change('save', () => api.putDevice({ device: input, createOnly: !device }))} />}
    {overlay?.kind === 'device' && device && <Dialog title={device.alias} className="connection-dialog" close={close}
      headerActions={<TooltipButton label="编辑连接" className="icon" disabled={blocked}
        onClick={() => setOverlay({ kind: 'device-form', alias: device.alias })}><Pencil /></TooltipButton>}>
      <dl className="connection-detail">
        <div><dt>主机</dt><dd>{addressParts(device.address).host}</dd></div>
        <div><dt>端口</dt><dd>{addressParts(device.address).port}</dd></div>
        <div><dt>SSH 用户</dt><dd>{device.username}</dd></div>
        <div><dt>服务器主机指纹</dt><dd>{device.fingerprint || '首次握手后记录'}</dd></div>
        <div><dt>账户 SSH 密钥</dt><dd>{deviceKey?.name ?? '需分配密钥'}</dd></div>
        <div><dt>连接链路</dt><dd>{['Clara Cloud', ...route.aliases, device.alias].join(' → ')}
          {upstreamIssue && <small className="connection-upstream-issue">{upstreamIssue}</small>}</dd></div>
        <div><dt>最近测试</dt><dd role="status">{operation === 'probe' ? '测试中…' : deviceTestLabel(device)}
          {!!device.keyId && !!device.checkedAt && <small>{formatDate.format(Number(device.checkedAt))}</small>}</dd></div>
      </dl>
      {!device.keyId && <p className="connections-feedback">请在编辑连接时分配账户 SSH 密钥，并将对应公钥添加到远程设备。</p>}
      {probeFailure && <p className="connection-error" role="status">{probeFailure}</p>}
      <div className="connection-access">
        <Switch label="启用" checked={device.enabled}
          disabled={blocked || !canEnable(device)} onChange={event => toggle(device, event.target.checked)} />
      </div>
      <div className="dialog-actions connection-detail-actions">
        <button type="button" className="plain danger" disabled={blocked} onClick={() => setOverlay({ kind: 'remove-device', alias: device.alias })}>删除连接</button>
        <button type="button" className="chip" disabled={blocked || !device.keyId} onClick={() => {
          void change('probe', () => api.probeDevice({ alias: device.alias })).catch(report)
        }}>{operation === 'probe' ? '测试中…' : '测试连接'}</button>
      </div>
    </Dialog>}
    {overlay?.kind === 'remove-device' && device && <ConfirmAction close={close} action={{
      title: '删除 SSH 连接',
      description: <>确定删除「{device.alias}」？{devices.some(item => item.jumpAlias === device.alias) && '请先解除它与其他连接的上游关联。'}</>, label: '删除', danger: true,
      run: () => change('remove', () => api.deleteDevice({ alias: device.alias })),
    }} />}

    {overlay?.kind === 'key-form' && <KeyForm busy={busy} close={close}
      save={name => change('create-key', () => api.createSSHKey({ name }))} />}
    {overlay?.kind === 'key' && key && <Dialog title={key.name} className="connection-dialog" close={close}>
      <dl className="connection-detail">
        <div><dt>公钥指纹</dt><dd>{key.fingerprint}</dd></div>
        <div><dt>创建时间</dt><dd>{formatDate.format(Number(key.createdAt))}</dd></div>
      </dl>
      <PublicKey value={key} report={report} />
      <div className="dialog-actions connection-detail-actions">
        <button type="button" className="plain danger" disabled={blocked} onClick={() => setOverlay({ kind: 'remove-key', id: key.id })}>删除密钥</button>
      </div>
    </Dialog>}
    {overlay?.kind === 'remove-key' && key && <ConfirmAction close={close} action={{
      title: '删除 SSH 密钥',
      description: <>确定删除「{key.name}」？{devices.some(device => device.keyId === key.id) && '请先解除它与现有连接的关联。'}{keys.length === 1 && '删除后将生成新的默认密钥。'}</>,
      label: '删除', danger: true,
      run: () => change('remove', () => api.deleteSSHKey({ id: key.id })),
    }} />}
  </div>
}
