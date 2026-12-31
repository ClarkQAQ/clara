import { useState } from 'react'
import { Copy } from 'lucide-react'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { reasonMessage } from '../../../web/src/shared/errors/errors'
import { t } from '../../../web/src/shared/i18n'
import { formatAccountTime } from '../../../web/src/shared/lib/account-time'
import { formatBytes } from '../../../web/src/shared/lib/format-bytes'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { SettingsGroup, StatusLabel } from '../../../web/src/shared/ui/forms/settings-components'
import { TooltipButton } from '../../../web/src/shared/ui/tooltip'
import { AccountInfo, AccountLink } from '@clara/admin/web/admin-account-ref'
import { capacity, readOnly, type Container, type State } from './model'

export function statusLabel(status: string) {
  switch (status) {
    case 'pending': return t('container.pending')
    case 'waiting': return t('container.waiting')
    case 'queued': return t('common.state.queued')
    case 'starting': return t('container.starting')
    case 'running': return t('common.state.running')
    case 'stopping': return t('common.state.stopping')
    case 'stopped': return t('container.stopped')
    case 'error': case 'failed': return t('common.state.failed')
    case 'done': case 'succeeded': case 'complete': case 'completed': return t('common.state.completed')
    default: return status
  }
}

function waitReason(item: Container) {
  if (item.error) return reasonMessage(item.error) ?? item.error
  if (item.wait) {
    switch (item.wait) {
      case 'node': return t('container.waitNode')
      case 'image': return t('container.waitImage')
      case 'migration': return t('container.waitMigration')
      case 'capacity': return t('container.waitCapacity')
      default: return reasonMessage(item.wait) ?? item.wait
    }
  }
  if (item.grant !== 'active') return
  if (readOnly(item)) return t('container.manualStop')
  if (item.desired !== 'running') {
    switch (item.stopReason) {
      case 'idle': return t('container.idleStop')
      case 'disconnect': return t('container.disconnectStop')
      case 'exit': return t('container.exitStopReason')
    }
  }
}

export function ContainerStatus({item}: {item: Container}) {
  const waiting = waitReason(item)
  const running = item.status === 'running'
  const label = item.grant === 'retained' ? t('container.retained') :
    item.grant === 'deleting' ? t('container.deleting') :
    item.desired === 'stopped' && running ? t('container.pendingStop') :
    item.desired === 'running' && item.status === 'stopped' ? t('container.pendingStart') : statusLabel(item.status)
  const tone = item.error ? 'danger' : item.wait || item.grant !== 'active' ? 'warning' : running ? 'success' : 'neutral'
  return <span className="container-status">
    <StatusLabel tone={tone}>{label}</StatusLabel>
    {waiting && <small>{waiting}</small>}
  </span>
}

export function Retention({item}: {item: Container}) {
  const {timezone} = usePreferences()
  if (item.grant === 'retained') {
    const minutes = Math.ceil((item.retainUntil - Date.now()) / 60000)
    const time = minutes > 1440 ? t('billing.duration.days', {count: Math.ceil(minutes / 1440)}) :
      minutes > 60 ? t('billing.duration.hours', {count: Math.ceil(minutes / 60)}) : t('billing.duration.minutes', {count: minutes})
    return <>{formatAccountTime(item.retainUntil, timezone)}
      <small>{minutes > 0 ? t('container.remaining', {time}) : t('container.waitingCleanup')}</small></>
  }
  return item.validUntil ? formatAccountTime(item.validUntil, timezone) : t('container.permanent')
}

export function Resources({item}: {item: Container}) {
  const current = item.applied?.cpus && capacity(item.applied)
  const target = capacity(item.policy)
  return <>{current || target}{!!current && current !== target && <small>{t('container.requested')} · {target}</small>}</>
}

export function ContainerAccount({item, state}: {item: Container; state: State}) {
  const [open, setOpen] = useState(false)
  const account = state.accounts[item.accountId]
  return <>
    <AccountLink account={account} fallback={item.accountId || undefined} open={() => setOpen(true)} />
    {open && account && <AccountInfo account={account} close={() => setOpen(false)} />}
  </>
}

export function Details({item, admin, state, close}: {item: Container; admin: boolean; state: State; close: () => void}) {
  const {timezone} = usePreferences()
  const report = useErrorReporter()
  const [copied, setCopied] = useState(false)
  const url = 'container://' + item.id + '/'
  const usage = item.usage
  const image = state.images?.[item.imageId]
  return <Dialog title={item.name} close={close} className="admin-detail container-details">
    <SettingsGroup>
      <dl className="log-fields">
        <dt>{t('common.status')}</dt><dd><ContainerStatus item={item} /></dd>
        <dt>{t('container.address')}</dt><dd><code>{url}</code>
          <TooltipButton label={t(copied ? 'common.copied' : 'container.copyAddress')} className="icon" onClick={() =>
            void navigator.clipboard.writeText(url).then(() => setCopied(true)).catch(report)}><Copy /></TooltipButton>
        </dd>
        {admin && <><dt>{t('admin.account')}</dt><dd><ContainerAccount item={item} state={state} /></dd></>}
        <dt>{t('container.source')}</dt><dd>{t(item.source === 'manual' ? 'container.manual' : 'container.subscription')}</dd>
        {item.source === 'subscription' && <><dt>{t('container.keepPriority')}</dt><dd>{item.priority}</dd></>}
        <dt>{t('common.createdAt')}</dt><dd>{formatAccountTime(item.createdAt, timezone)}</dd>
        <dt>{t(item.grant === 'retained' ? 'container.cleanup' : 'column.validUntil')}</dt><dd><Retention item={item} /></dd>
        {!!item.applied?.cpus && <><dt>{t('container.current')}</dt><dd>{capacity(item.applied)}</dd></>}
        {(!item.applied?.cpus || capacity(item.applied) !== capacity(item.policy)) &&
          <><dt>{t('container.requested')}</dt><dd>{capacity(item.policy)}</dd></>}
        {item.restartAt && <><dt>{t('container.restartAt')}</dt><dd>{t(item.restartAt === 'idle' ? 'container.idle' :
          item.restartAt === 'next_start' ? 'container.nextStart' : 'container.immediate')}</dd></>}
        {admin && <>
          <dt>{t('container.nodes')}</dt><dd>{state.nodes[item.nodeId]?.name || item.nodeId || '—'}</dd>
          {item.targetNodeId && <><dt>{t('container.destination')}</dt><dd>{state.nodes[item.targetNodeId]?.name || item.targetNodeId}</dd></>}
          <dt>{t('container.image')}</dt><dd>{image?.name || item.imageId || '—'}{image && <small>{image.digest}</small>}</dd>
          <dt>{t('container.revision')}</dt><dd>{item.revision}</dd>
          <dt>{t('container.binding')}</dt><dd>{item.bindingVersion}</dd>
        </>}
      </dl>
    </SettingsGroup>
    {usage && <SettingsGroup title={t('container.resources')} headingLevel="h3">
      <dl className="log-fields">
        <dt>{t('container.usageCPU')}</dt><dd>{+usage.cpuPercent.toFixed(2)}%</dd>
        <dt>{t('container.usageMemory')}</dt><dd>{formatBytes(BigInt(usage.memoryBytes))}</dd>
        <dt>{t('container.usageDisk')}</dt><dd>{formatBytes(BigInt(usage.diskBytes))}</dd>
        {Object.entries(usage.volumes ?? {}).map(([id, value]) => <div className="container-volume-use" key={id}>
          <dt>{state.volumes?.[id]?.path || id}</dt><dd>{formatBytes(BigInt(value))}</dd>
        </div>)}
        <dt>{t('container.tasks')}</dt><dd>{usage.tasks}</dd>
        {usage.exitCode != null && <><dt>{t('container.exitCode')}</dt><dd>{usage.exitCode}</dd></>}
        {!!usage.retry && <><dt>{t('container.retries')}</dt><dd>{usage.retry}</dd></>}
        <dt>{t('container.lastSeen')}</dt><dd>{formatAccountTime(usage.at, timezone)}</dd>
      </dl>
    </SettingsGroup>}
  </Dialog>
}
