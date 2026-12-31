import { usePageRevision } from '../../../web/src/shared/api/page-events'
import { ChevronDown, ChevronRight, Clock3, Cpu, HardDrive, Layers, MemoryStick, MessagesSquare, Monitor, Power, Server, Terminal, type LucideIcon } from 'lucide-react'
import { createContext, useContext, useEffect, useState, type ReactNode } from 'react'
import type { DeviceActivity, GetDeviceStatusResponse } from '../../../web/src/rpc/cloud/v1/workspace_pb'
import { api } from '../../../web/src/shared/api/api'
import { reasonMessage } from '../../../web/src/shared/errors/errors'
import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { t } from '../../../web/src/shared/i18n'
import { formatAccountDateTime } from '../../../web/src/shared/lib/account-time'
import { formatBytes } from '../../../web/src/shared/lib/format-bytes'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { sessionPlatforms } from './device-labels'
import { connectionState, stateLabel } from './device-status'

export const DeviceNavigation = createContext<{open?: (id: string) => boolean; newTab: boolean}>({newTab: false})
export type DeviceTarget = {kind: 'desktop' | 'ssh'; id: string; name: string; accountId?: string}

function useDeviceStatus({kind, id, accountId}: DeviceTarget) {
  const [status, setStatus] = useState<GetDeviceStatusResponse>()
  const [issue, setIssue] = useErrorMessage()
  const revision = usePageRevision(accountId ? ['devices', 'terminals', 'admin-devices'] : ['devices', 'terminals'])
  useEffect(() => {
    let controller: AbortController | undefined
    async function refresh() {
      controller = new AbortController()
      const {signal} = controller
      try {
        const next = accountId === undefined
          ? await api.getDeviceStatus({kind, id}, {signal})
          : await api.adminGetDeviceStatus({accountId, kind, id}, {signal})
        if (signal.aborted) return
        setStatus(next)
        setIssue(undefined)
      } catch (error) {
        if (!signal.aborted) {
          setStatus(undefined)
          setIssue(error)
        }
      }
    }
    function stop() {
      controller?.abort()
    }
    function visibility() {
      stop()
      if (!document.hidden) void refresh()
    }
    visibility()
    document.addEventListener('visibilitychange', visibility)
    return () => {
      stop()
      document.removeEventListener('visibilitychange', visibility)
    }
  }, [kind, id, accountId, revision])
  return {status, issue}
}

function Row({icon: Icon, label, children, reason}: {icon: LucideIcon; label: string; children: ReactNode; reason?: string}) {
  return <div className="device-stat"><Icon aria-hidden="true" />{label}<span title={reason && reasonMessage(reason)}>{children || '—'}</span></div>
}

function Usage({label, value, reason}: {label: string; value?: number; reason?: string}) {
  return <div className="device-meter" data-high={value !== undefined && value >= 80} title={reason && reasonMessage(reason)}>
    {label}<span>{value !== undefined && <i style={{width: value + '%'}} />}</span>
    <b>{value === undefined ? '—' : Math.round(value) + '%'}</b>
  </div>
}

function ActivityList({activity, close}: {activity: DeviceActivity; close: () => void}) {
  const [expanded, expand] = useState(false)
  const {open, newTab} = useContext(DeviceNavigation)
  const {runningCount, terminalCount, conversations} = activity
  const arrow = expanded ? <ChevronDown /> : <ChevronRight />
  const count = <><MessagesSquare />{t('connections.runningChats')}<span>{String(runningCount)}{conversations.length > 0 && arrow}</span></>
  return <>
    {conversations.length ? <button className="device-stat" type="button" aria-expanded={expanded} onClick={() => expand(!expanded)}>{count}</button>
      : <div className="device-stat">{count}</div>}
    {expanded && conversations.length > 0 && <div className="device-chats">
      {conversations.map(chat => chat.temporary ? <span key={chat.id}>{t('app.temporaryChat')}</span>
        : <a key={chat.id} href={'/#chat=' + encodeURIComponent(chat.id)} target={newTab ? '_blank' : undefined} rel="noopener"
          onClick={event => {
            if (newTab || !open || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey || event.button !== 0) return
            event.preventDefault()
            if (open(chat.id)) close()
          }}>{chat.locked ? t('connections.terminalLocked') : chat.title || t('app.newChat')}
          {!chat.locked && (chat.directories.length ? chat.directories.map(path => <code key={path}>{path}</code>) : <code>—</code>)}
        </a>)}
    </div>}
    <Row icon={Terminal} label={t('connections.terminals')}>{String(terminalCount)}</Row>
  </>
}

export function DeviceStatusCard({target, close}: {target: DeviceTarget; close: () => void}) {
  const {timezone} = usePreferences()
  const {status, issue} = useDeviceStatus(target)
  const {connection, activity, spec, specSampledAt, usage, reason, missing = {}} = status ?? {}
  const {checkedAt, lastSeenAt} = connection ?? {}
  const state = connectionState(connection)
  const showCheck = !!checkedAt && (state === 'online' || checkedAt !== specSampledAt)
  const showSeen = !!lastSeenAt && lastSeenAt !== checkedAt && lastSeenAt !== specSampledAt
  const warning = issue || (reason && !['device_offline', 'device_paused'].includes(reason) &&
    !(state === 'pending' && reason === 'device_status_pending') && reasonMessage(reason))
  const knownOnly = !status?.sampledAt && !specSampledAt
  return <div className="device-card">
    <strong className="device-card-head">{connection?.name || target.name}</strong>
    {!status && !issue && <div role="status">{t('common.loading')}</div>}
    {connection && <section>
      <h4>{t('connections.activity')}</h4>
      <div className="device-stat"><Power aria-hidden="true" />{t('common.status')}<span data-state={state}>{stateLabel(state)}</span></div>
      {showCheck && <Row icon={Clock3} label={t('connections.checked')}>{formatAccountDateTime(checkedAt, timezone)}</Row>}
      {showSeen && <Row icon={Clock3} label={target.kind === 'ssh' ? t('connections.reachable') : t('connections.lastSeen')}>
        {formatAccountDateTime(lastSeenAt, timezone)}
      </Row>}
      {activity && <ActivityList activity={activity} close={close} />}
    </section>}
    {warning && <div role="status">{warning}</div>}
    {state === 'online' && usage && <section className="device-usage">
      <h4>{t('connections.usage')}</h4>
      <Usage label={t('connections.cpu')} value={usage.cpuPercent} reason={missing.cpu_percent} />
      <Usage label={t('connections.memoryUsage')} value={usage.memoryPercent} reason={missing.memory_percent} />
      <Usage label={t('connections.diskUsage')} value={usage.diskPercent} reason={missing.disk_percent} />
      {(spec?.os !== 'windows' || usage.load1 !== undefined) && <div className="device-stat">
        {t('connections.load')}<span title={missing.load_1 && reasonMessage(missing.load_1)}>{usage.load1?.toFixed(2) ?? '—'}</span>
      </div>}
    </section>}
    {spec && <section className="device-spec">
      <h4>{t('connections.spec')}</h4>
      <Row icon={Monitor} label={t('connections.os')} reason={missing.os}>{sessionPlatforms[spec.os] ?? spec.os}</Row>
      {(!knownOnly || !!spec.arch) && <Row icon={Layers} label={t('connections.arch')} reason={missing.arch}>{spec.arch}</Row>}
      {(!knownOnly || !!spec.cpus) && <Row icon={Cpu} label={t('connections.cpus')} reason={missing.cpus}>{spec.cpus}</Row>}
      {(!knownOnly || !!spec.memoryBytes) && <Row icon={MemoryStick} label={t('connections.memory')} reason={missing.memory_bytes}>{!!spec.memoryBytes && formatBytes(spec.memoryBytes)}</Row>}
      {(!knownOnly || !!spec.diskBytes || spec.volume) && <Row icon={HardDrive} label={t('connections.disk')} reason={missing.disk_bytes || missing.volume}>
        {[spec.volume, !!spec.diskBytes && formatBytes(spec.diskBytes).replace(' ', '\u00a0')].filter(Boolean).join(' · ')}
      </Row>}
      {(!knownOnly || !!spec.hostname) && <Row icon={Server} label={t('connections.hostname')} reason={missing.hostname}>{spec.hostname}</Row>}
      {!!specSampledAt && (!showCheck || specSampledAt !== checkedAt) &&
        <Row icon={Clock3} label={t('connections.sampled')}>{formatAccountDateTime(specSampledAt, timezone)}</Row>}
    </section>}
  </div>
}
