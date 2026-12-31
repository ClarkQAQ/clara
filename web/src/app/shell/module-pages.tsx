import { Suspense, type ComponentType } from 'react'
import type { LucideIcon } from 'lucide-react'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'
import { t } from '../../shared/i18n'
import { appPages, matchPageRoute } from '../routing/app-routes'
import { workspacePages } from './modules.gen'

export type ModulePageProps = {
  account: Account
  section?: string
  params: Readonly<Partial<Record<string, string>>>
  navigate: (section: string, params?: Record<string, string>) => void
}

export type WorkspaceDestination = {
  routes: readonly [keyof typeof appPages, ...(keyof typeof appPages)[]]
  order?: number
  label: () => string
  icon: LucideIcon
  Page: ComponentType<ModulePageProps>
}

export const destinations: Record<string, WorkspaceDestination> = workspacePages
const sections = Object.values(destinations).flatMap(item => item.routes)
  .sort((a, b) => appPages[a].split(':').length - appPages[b].split(':').length)

export function moduleSectionAt(path: string) {
  return sections.find(section => matchPageRoute(path, appPages[section]) !== undefined)
}

export function destinationFor(section?: string) {
  return Object.keys(destinations).find(id => destinations[id].routes.some(route => route === section))
}

export function modulePath(section: string, params: Record<string, string> = {}) {
  const key = sections.find(key => key === section)
  if (!key) throw new Error('Unknown page ' + section)
  return appPages[key].split('/').map(segment => {
    if (!segment.startsWith(':')) return segment
    const value = params[segment.slice(1)]
    if (!value) throw new Error('Missing parameter ' + segment)
    return encodeURIComponent(value)
  }).join('/')
}

export function ModulePages({path, ...props}: Omit<ModulePageProps, 'params'> & {path: string}) {
  const section = sections.find(key => key === props.section)
  const raw = section && matchPageRoute(path, appPages[section])
  const params = Object.fromEntries(Object.entries(raw ?? {}).map(([key, value]) => {
    try { return [key, decodeURIComponent(value ?? '')] } catch { return [key, value] }
  }))
  const active = destinationFor(props.section)
  return Object.entries(destinations).map(([key, {Page}]) =>
    <Suspense key={key} fallback={<section className="workspace-page" role="status">{t('common.loading')}</section>}>
      <Page {...props} params={key === active ? params : {}} section={key === active ? props.section : undefined} />
    </Suspense>)
}
