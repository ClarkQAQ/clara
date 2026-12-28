import { rich, t } from '../../shared/i18n'
import { Pencil, Plus } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'
import type { ErrorHandler } from '../../shared/errors/error-handler'
import { DisplayError } from '../../shared/errors/errors'
import { accountNameWithIdentity } from '../../shared/lib/account-identity'
import { formatAccountTime, shortDateTime } from '../../shared/lib/account-time'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { ConfirmAction, Dialog } from '../../shared/ui/dialog'
import { Switch } from '../../shared/ui/form-controls'
import { PageHeading, SettingsTabPanels, type PageHeadingProps } from '../../shared/ui/forms/settings-components'
import { TooltipButton } from '../../shared/ui/tooltip'
import { claraBrandName } from '../personal-agent/personal-agent-name'
import { deviceSettingsTarget } from '../settings/settings-route'
import { ConnectionNameForm } from './desktop-device'
import { DeviceForm } from './device-form'
import { HostedTerminals } from './hosted-terminals'
import { revokeCodeDescription } from './device-labels'
import { DeviceList, views, type Overlay, type View } from './device-list'
import {
  addressParts, canEnable, describeProbeFailure, deviceTestLabel, unavailableUpstream, upstreamRoute,
} from './device-status'
import { CopyPublicKey, PublicKey } from './public-key'
import { useConnections } from './use-connections'
import './connections.css'

type ConnectionsProps = {report: ErrorHandler} & (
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
  const connections = useConnections(admin?.account.id)
  const {client, snapshot, issue, loading, operation, change, toggle} = connections
  const showSSH = !!admin || !!snapshot?.sshEnabled
  const view = showSSH ? selectedView : 'desktop'
  useEffect(() => {
    if (!snapshot || !target) return
    const label = document.getElementById(target.kind + '-' + target.id)
    if (label) {
      label.focus({preventScroll: true})
      label.scrollIntoView({block: 'center'})
    } else {
      report(new DisplayError(() => t('connections.unavailable')))
    }
    setTarget(undefined)
  }, [snapshot, target, report])
  const probeUnavailable = admin?.account.disabled ? t('connections.accountDisabled') : snapshot && !snapshot.sshEnabled ? t('connections.sshDisabled') : ''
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
    setOverlay(view === 'keys' ? { kind: 'key-form' } : { kind: 'device-form' })
  }

  const action = 'add' in current && <button ref={add} type="button" className="primary" disabled={blocked} onClick={addItem}>
    <Plus />{current.add}
  </button>
  const rows = <DeviceList view={view} showSSH={showSSH} connections={connections} blocked={blocked} report={report}
    open={(target, button) => {
      opener.current = button
      setOverlay(target)
    }} />
  const devicesPanel = showSSH ? <SettingsTabPanels label={t('connections.type')} tabs={views} active={view} select={setView}>
    {view === 'ssh' && probeUnavailable && <p className="connection-notice" role="status">{t('connections.cannotTest', { reason: probeUnavailable })}</p>}
    {rows}
  </SettingsTabPanels> : rows
  const panel = <>{devicesPanel}<HostedTerminals connections={connections} blocked={blocked} /></>

  return <>
    {admin ? <Dialog className="account-connections-dialog" title={t('connections.manage')} description={accountNameWithIdentity(admin.account)}
      close={admin.close} closeDisabled={!!operation} headerActions={action && <div className="settings-page-actions">{action}</div>}>
      {panel}
    </Dialog> : <div className="connections-page">
      <PageHeading {...heading} actions={action} />
      {panel}
    </div>}

    {overlay?.kind === 'rename-desktop' && <ConnectionNameForm desktopName={overlay.device.name} busy={busy} close={close}
      save={name => change('rename-desktop', () => client.renameDesktopDevice({id: overlay.device.id, name}))} />}
    {overlay?.kind === 'revoke-desktop' && <ConfirmAction close={close} action={{
      title: t('connections.revokeCode'),
      description: revokeCodeDescription(overlay.device.name),
      label: t('connections.revoke'), danger: true,
      run: () => change('revoke', () => client.revokeSession({id: overlay.device.sessionId})),
    }} />}
    {overlay?.kind === 'device-form' && <DeviceForm device={device} keys={keys} devices={deviceIndex}
      close={close} busy={busy} report={report} save={input => change('save', () => client.putDevice({ device: input, createOnly: !device }))} />}
    {overlay?.kind === 'device' && device && <Dialog title={device.alias} className="connection-dialog" close={close}
      headerActions={<TooltipButton label={t('connections.edit')} className="icon" disabled={blocked}
        onClick={() => setOverlay({ kind: 'device-form', alias: device.alias })}><Pencil /></TooltipButton>}>
      <dl className="connection-detail">
        <div><dt>{t('connections.host')}</dt><dd>{addressParts(device.address).host}</dd></div>
        <div><dt>{t('connections.port')}</dt><dd>{addressParts(device.address).port}</dd></div>
        <div><dt>{t('connections.user')}</dt><dd>{device.username}</dd></div>
        <div><dt>{t('connections.fingerprint')}</dt><dd>{device.fingerprint || t('connections.unknown')}</dd></div>
        <div><dt>{t('connections.keys')}</dt><dd className="connection-key">
          {deviceKey ? <>{deviceKey.name}<CopyPublicKey key={deviceKey.id} value={deviceKey} report={report} iconOnly /></> : t('connections.keyRequired')}
        </dd></div>
        <div><dt>{t('connections.route')}</dt><dd>{[claraBrandName, ...route.aliases, device.alias].join(' → ')}
          {upstreamIssue && <small className="connection-upstream-issue">{upstreamIssue}</small>}</dd></div>
        <div><dt>{t('connections.lastTest')}</dt><dd role="status">{operation === 'probe' ? t('connections.testing') : deviceTestLabel(device)}
          {!!device.keyId && !!device.checkedAt && <small>{formatAccountTime(device.checkedAt, timezone, shortDateTime)}</small>}</dd></div>
      </dl>
      {!device.keyId && <p className="connections-feedback">{t('connections.assign')}</p>}
      {probeFailure && <p className="connection-error" role="status">{probeFailure}</p>}
      <div className="connection-access">
        <Switch label={t('common.enable')} checked={device.enabled}
          disabled={blocked || !canEnable(device)} onChange={event => void toggle(device, event.target.checked).catch(report)} />
      </div>
      <div className="dialog-actions connection-detail-actions">
        <button type="button" className="plain danger" disabled={blocked} onClick={() => setOverlay({ kind: 'remove-device', alias: device.alias })}>{t('connections.delete')}</button>
        <button type="button" className="chip" disabled={blocked || !!probeUnavailable || !device.keyId} onClick={() => {
          void change('probe', () => client.probeDevice({ alias: device.alias })).catch(report)
        }}>{operation === 'probe' ? t('connections.testing') : t('connections.test')}</button>
      </div>
    </Dialog>}
    {overlay?.kind === 'remove-device' && device && <ConfirmAction close={close} action={{
      title: t('connections.deleteSsh'),
      description: <>{rich('connections.confirmDelete', { alias: device.alias, warning: devices.some(item => item.jumpAlias === device.alias) && t('connections.unlink') })}</>, label: t('common.delete'), danger: true,
      run: () => change('remove', () => client.deleteDevice({ alias: device.alias })),
    }} />}

    {overlay?.kind === 'key-form' && <ConnectionNameForm busy={busy} close={close}
      save={name => change('create-key', () => client.createSSHKey({ name }))} />}
    {overlay?.kind === 'key' && key && <Dialog title={key.name} className="connection-dialog" close={close}>
      <dl className="connection-detail">
        <div><dt>{t('connections.publicFingerprint')}</dt><dd>{key.fingerprint}</dd></div>
        <div><dt>{t('common.createdAt')}</dt><dd>{formatAccountTime(key.createdAt, timezone, shortDateTime)}</dd></div>
      </dl>
      <PublicKey value={key} report={report} />
      <div className="dialog-actions connection-detail-actions">
        <button type="button" className="plain danger" disabled={blocked} onClick={() => setOverlay({ kind: 'remove-key', id: key.id })}>{t('connections.deleteKey')}</button>
      </div>
    </Dialog>}
    {overlay?.kind === 'remove-key' && key && <ConfirmAction close={close} action={{
      title: t('connections.deleteSshKey'),
      description: <>{rich('connections.confirmKey', { name: key.name, warning: devices.some(device => device.keyId === key.id) && t('connections.unlinkKey'), replacement: !admin && keys.length === 1 && t('connections.replaceKey') })}</>,
      label: t('common.delete'), danger: true,
      run: () => change('remove', () => client.deleteSSHKey({ id: key.id })),
    }} />}
  </>
}
