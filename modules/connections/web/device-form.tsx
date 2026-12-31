import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { t } from '../../../web/src/shared/i18n'
import { useRef, useState } from 'react'
import type { ErrorHandler } from '../../../web/src/shared/errors/error-handler'
import type { Device, SSHKey } from '../../../web/src/rpc/cloud/v1/workspace_pb'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { Switch } from '../../../web/src/shared/ui/form-controls'
import { SettingsDisclosure } from '../../../web/src/shared/ui/forms/settings-components'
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
  const [issue, setFailure] = useErrorMessage()
  const selectedKey = keyId ? keys.find(key => key.id === keyId) : keys[0]
  const createDefaultKey = !device && !keys.length
  const canSave = !busy && (createDefaultKey || !!selectedKey)
  const { host, port } = addressParts(device?.address ?? '')
  const jumps = Array.from(devices.values()).filter(item => !upstreamRoute(devices, item.alias, device?.alias).cycle)
  const jumpIssue = unavailableUpstream(devices, upstreamRoute(devices, jumpAlias, device?.alias))

  return <Dialog title={device ? t('connections.editSsh') : t('connections.addSsh')} className="connection-dialog"
    close={close} closeDisabled={busy} initialFocus={device ? hostInput : aliasInput}>
    <form className="work-form connection-form" onSubmit={event => {
      event.preventDefault()
      if (!canSave) return
      const fields = new FormData(event.currentTarget)
      const read = (field: string) => String(fields.get(field) ?? '').trim()
      const alias = read('alias')
      if (!device && devices.has(alias)) {
        setFailure(new DisplayError(() => t('connections.duplicateAlias')))
        return
      }
      const hostname = read('host').replace(/^\[|\]$/g, '')
      const address = `${hostname.includes(':') ? `[${hostname}]` : hostname}:${Number(read('port'))}`
      setFailure(undefined)
      void save({
        alias, address, username: read('username'), fingerprint: read('fingerprint'),
        keyId: selectedKey?.id ?? '', jumpAlias, enabled: fields.has('enabled'),
      }).then(close).catch(setFailure)
    }}>
      <fieldset disabled={busy}>
        <div className="connection-form-group">
          <label>{t('connections.alias')}<input ref={aliasInput} name="alias" defaultValue={device?.alias} readOnly={!!device}
            pattern="[a-z0-9][a-z0-9\-]{0,62}" maxLength={63} placeholder="dev" required /></label>
          <div className="connection-address-fields">
            <label>{t('connections.host')}<input ref={hostInput} name="host" defaultValue={host} placeholder="host.example.com" required /></label>
            <label>{t('connections.port')}<input name="port" type="number" min={1} max={65535} step={1} defaultValue={port} required /></label>
          </div>
          <label>{t('connections.user')}<input name="username" defaultValue={device?.username} maxLength={128} autoComplete="off" required /></label>
          <label>{t('connections.fingerprint')}<input name="fingerprint" defaultValue={device?.fingerprint} placeholder="SHA256:…" /></label>
        </div>
        {!createDefaultKey && <div className="connection-form-group">
          <label>{t('connections.keys')}<select name="key" value={selectedKey?.id ?? ''} onChange={event => setKeyId(event.target.value)} required>
            <option value="" disabled>{keys.length ? t('connections.chooseKey') : t('connections.createFirst')}</option>
            {keys.map(key => <option key={key.id} value={key.id}>{key.name}</option>)}
          </select></label>
          {selectedKey && <SettingsDisclosure title={t('connections.viewKey')} key={selectedKey.id}>
            <PublicKey value={selectedKey} report={report} />
          </SettingsDisclosure>}
        </div>}
        <div className="connection-form-group">
          <label>{t('connections.jump')}<select name="jump" value={jumpAlias} onChange={event => setJumpAlias(event.target.value)}>
            <option value="">{t('connections.direct')}</option>
            {jumps.map(jump => <option key={jump.alias} value={jump.alias}>
              {jump.alias}{!jump.keyId ? t('connections.needsKey') : !jump.enabled ? t('connections.notEnabled') : ''}
            </option>)}
          </select></label>
          {jumpIssue && <p className="connection-upstream-issue" role="status">{jumpIssue}</p>}
          <div className="connection-access">
            <Switch label={t('common.enable')} name="enabled" defaultChecked={device?.enabled ?? false} />
          </div>
        </div>
      </fieldset>
      {issue && <p className="connection-error" role="alert">{issue}</p>}
      <div className="dialog-actions">
        <button type="button" className="chip" disabled={busy} onClick={close}>{t('common.cancel')}</button>
        <button className="primary" disabled={!canSave}>{busy ? t('app.saving') : createDefaultKey ? t('connections.generate') : t('common.save')}</button>
      </div>
    </form>
  </Dialog>
}
