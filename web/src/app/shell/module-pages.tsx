import { Suspense, type ComponentType } from 'react'
import type { LucideIcon } from 'lucide-react'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'
import { t } from '../../shared/i18n'
import { appPages, matchPageRoute } from '../routing/app-routes'
import { workspacePages } from './modules.gen'

export type ModulePageProps = {
  account: Account
  section?: string
  navigate: (section: string) => void
}

export type WorkspaceDestination = {
  routes: readonly [keyof typeof appPages, ...(keyof typeof appPages)[]]
  label: () => string
  icon: LucideIcon
  Page: ComponentType<ModulePageProps>
}

export const destinations: Record<string, WorkspaceDestination> = workspacePages
const sections = Object.values(destinations).flatMap(item => item.routes)

export function moduleSectionAt(path: string) {
  return sections.find(section => matchPageRoute(path, appPages[section]) !== undefined)
}

export function destinationFor(section?: string) {
  return Object.keys(destinations).find(id => destinations[id].routes.some(route => route === section))
}

export function modulePath(section: string) {
  const key = sections.find(key => key === section)
  if (!key) throw new Error('Unknown page ' + section)
  return appPages[key]
}

export function ModulePages(props: ModulePageProps) {
  const active = destinationFor(props.section)
  return Object.entries(destinations).map(([key, {Page}]) =>
    <Suspense key={key} fallback={<section className="workspace-page" role="status">{t('common.loading')}</section>}>
      <Page {...props} section={key === active ? props.section : undefined} />
    </Suspense>)
}
