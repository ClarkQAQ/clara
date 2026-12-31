import type { AccountReference } from '../../../web/src/rpc/cloud/v1/observability_pb'
import { t } from '../../../web/src/shared/i18n'

export type Capacity = {cpus: number; memoryMiB: number; diskMiB: number}
export type Policy = Capacity & {
  count: number
  nodeId?: string
  nodeIds?: string[]
  placement?: string
  admission?: string
  nodeChange?: string
  up?: string
  down?: string
  mixed?: string
  imageId?: string
  start?: string
  alwaysRunning?: boolean
  idleMinutes?: number
  reserveCompute?: boolean
  autoMigrate?: boolean
  offline?: boolean
  command?: string
  script?: string
  exit?: string
  restart?: string
  maxRetries?: number
}

export type Entity = {id: string; name: string}
export type Node = Entity & Capacity & {
  platforms?: string[]
  disconnect: string
  graceSeconds: number
  reconnect: string
  disabled: boolean
  online: boolean
  lastSeenAt: number
  imageIds: string[]
}
export type Container = Entity & {
  accountId: string
  source: 'manual' | 'subscription'
  priority: number
  createdAt: number
  validUntil: number
  retainUntil: number
  retentionDays: number
  grant: string
  policy: Policy
  applied: Policy
  imageId: string
  nodeId: string
  targetNodeId?: string
  desired: string
  stopReason: string
  status: string
  wait?: string
  error?: string
  revision: number
  manualStop?: boolean
  bindingVersion: number
  restartAt?: string
  usage?: {
    cpuPercent: number
    memoryBytes: number
    diskBytes: number
    volumes?: Record<string, number>
    tasks: number
    exitCode?: number
    retry: number
    at: number
  }
}
export type Volume = Entity & {nodeId: string; sizeMiB: number; containerId: string; path: string; retain: boolean}
export type Image = Entity & {platform: string; digest: string; size: number}
export type Artifact = Entity & {containerId: string; kind: string; size: number; expiresAt: number}
export type Job = {
  id: string
  action: string
  target: string
  state: string
  error?: string
  createdAt: number
  phase?: string
  bytes?: number
  total?: number
  nodeId?: string
  destination?: string
  artifactId?: string
  imageId?: string
}
export type State = {
  accounts: Record<string, AccountReference>
  settings: {defaultImageId: string; retentionDays: number; exportHours: number; backupDays: number}
  nodes: Record<string, Node>
  containers: Record<string, Container>
  images: Record<string, Image>
  volumes: Record<string, Volume>
  artifacts: Record<string, Artifact>
  jobs: Record<string, Job>
}

export function parsePolicy(json?: string): Policy | undefined {
  if (!json) return
  try {
    return JSON.parse(json)
  } catch {
    return
  }
}

export function newPolicy(): Policy {
  return {count: 1, cpus: 1, memoryMiB: 1024, diskMiB: 10240}
}

function size(mib: number) {
  return mib && mib % 1024 === 0 ? mib / 1024 + '\u00a0GiB' : mib + '\u00a0MiB'
}

export function capacity(value: Capacity) {
  return t('container.spec', {cpus: value.cpus, memory: size(value.memoryMiB), disk: size(value.diskMiB)})
}

export function quota(json?: string) {
  const value = parsePolicy(json)
  return value?.count ? t('container.quota', {count: value.count, spec: capacity(value)}) : ''
}

export function readOnly(container: Container) {
  return container.grant !== 'active' || !!container.manualStop || container.stopReason === 'manual'
}
