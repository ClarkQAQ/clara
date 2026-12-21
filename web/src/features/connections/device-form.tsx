import { useRef, useState } from 'react'
import type { ErrorHandler } from '../../shared/errors/error-handler'
import type { Device, SSHKey } from '../../rpc/cloud/v1/workspace_pb'
import { errorMessage } from '../../shared/errors/errors'
import { Dialog } from '../../shared/ui/dialog'
import { Switch } from '../../shared/ui/form-controls'
import { SettingsDisclosure } from '../../shared/ui/forms/settings-components'
import {
  addressParts, unavailableUpstream, upstreamRoute, type ConnectionIndex, type DeviceInput,
} from './device-status'
import { PublicKey } from './public-key'

export function DeviceForm({ device, keys, devices, busy, close, save, report }: {
  device?: Device; keys: SSHKey[]; devices: ConnectionIndex; busy: boolean
  close: () => void; save: (input: DeviceInput) => Promise<void>; report: ErrorHandler
}) {
  const aliasInput = useRef<HTMLInputElement>(null)
  const hostInput = useRef<HTMLInputElement>(null)
  const [keyId, setKeyId] = useState(device?.keyId || keys[0]?.id)
  const [jumpAlias, setJumpAlias] = useState(device?.jumpAlias || '')
  const [issue, setIssue] = useState('')
  const selectedKey = keyId ? keys.find(key => key.id === keyId) : keys[0]
  const createDefaultKey = !device && !keys.length
  const canSave = !busy && (createDefaultKey || !!selectedKey)
  const { host, port } = addressParts(device?.address ?? '')
  const jumps = Array.from(devices.values()).filter(item => !upstreamRoute(devices, item.alias, device?.alias).cycle)
  const jumpIssue = unavailableUpstream(devices, upstreamRoute(devices, jumpAlias, device?.alias))

  return <Dialog title={device ? '编辑 SSH 连接' : '添加 SSH 连接'} className="connection-dialog"
    close={close} closeDisabled={busy} initialFocus={device ? hostInput : aliasInput}>
    <form className="work-form connection-form" onSubmit={event => {
      event.preventDefault()
      if (!canSave) return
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
        keyId: selectedKey?.id ?? '', jumpAlias, enabled: fields.has('enabled'),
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
        {!createDefaultKey && <div className="connection-form-group">
          <label>账户 SSH 密钥<select name="key" value={selectedKey?.id ?? ''} onChange={event => setKeyId(event.target.value)} required>
            <option value="" disabled>{keys.length ? '选择账户密钥' : '请先创建 SSH 密钥'}</option>
            {keys.map(key => <option key={key.id} value={key.id}>{key.name}</option>)}
          </select></label>
          {selectedKey && <SettingsDisclosure title="查看所选公钥" key={selectedKey.id}>
            <PublicKey value={selectedKey} report={report} />
          </SettingsDisclosure>}
        </div>}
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
        <button className="primary" disabled={!canSave}>{busy ? '保存中…' : createDefaultKey ? '创建密钥并保存' : '保存'}</button>
      </div>
    </form>
  </Dialog>
}
