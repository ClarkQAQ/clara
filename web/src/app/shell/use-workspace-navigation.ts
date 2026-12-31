import React, { useCallback, useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from 'react'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'
import type { Conversation } from '../../rpc/cloud/v1/conversations_pb'
import type { SecurityReturn } from '@clara/account/web/account-security-auth'
import type { SettingsSection } from '@clara/settings/web/settings-route'
import type { AdminSection } from '@clara/admin/web/admin-route'
import type { SharedStorageRoute } from '@clara/sharing/web/share-route'
import { confirmKnowledgeNavigation, knowledgePath, type KnowledgeRoute } from '@clara/knowledge/web/knowledge-route'
import type { useLibraryViewer } from '@clara/storage/web/viewer/use-library-viewer'
import { libraryFileID } from '@clara/storage/web/library-id'
import type { Destination } from './sidebar-destination-preferences'
import { destinations } from './module-pages'
import type { DeviceReference } from '@clara/chat/web/composer/editor/composer-content'
import type { useNavigationDrawer } from './use-navigation-drawer'
import type { useTemporaryChat } from '@clara/chat/web/use-temporary-chat'

export type ShellProps = {
  account: Account
  setAccount: (value: Account | undefined) => void
  workspaceHash: string
  updateWorkspace: (id: string) => void
  admin?: AdminSection
  openAdmin: (section: AdminSection) => void
  settings?: SettingsSection
  openSettings: (section: SettingsSection, device?: DeviceReference) => void
  leaveManagement: () => void
  openWorkspace: () => void
  spaceRoute?: KnowledgeRoute
  updateSpaceRoute: (route?: KnowledgeRoute) => void
  sharedRoute?: SharedStorageRoute
  updateSharedStorage: (entryId?: string) => void
  moduleSection?: string
  modulePathname: string
  updateModuleRoute: (section?: string, params?: Record<string, string>) => void
  securityReturn?: SecurityReturn
  consumeSecurityReturn: () => void
}

export type WorkspacePage = 'chat' | 'schedule'
export type Page = WorkspacePage | 'spaces' | 'module' | 'settings' | 'admin'

export function useWorkspaceNavigation({props, navigation, viewer, session, navigationVersion,
  setHomeDraft, page, setPage, openChat}: {
  props: ShellProps
  navigation: ReturnType<typeof useNavigationDrawer>
  viewer: ReturnType<typeof useLibraryViewer>
  session: ReturnType<typeof useTemporaryChat>
  navigationVersion: React.RefObject<number>
  setHomeDraft: React.Dispatch<React.SetStateAction<number>>
  page: Page
  setPage: (page: WorkspacePage) => void
  openChat: (id: string, opening?: Conversation) => void
}) {
  const {admin, settings, openSettings, openAdmin, leaveManagement, openWorkspace,
    spaceRoute, updateSpaceRoute, moduleSection, updateModuleRoute, updateSharedStorage} = props
  const {drawer, sidebar, mobile, setDrawer, setRailMenu, setSearch, navButton, profileButton} = navigation
  const {temporary, endTemporary} = session
  const moduleOpen = moduleSection !== undefined
  const managementOpen = admin !== undefined || settings !== undefined
  const [searchFolderVersion, setSearchFolderVersion] = useState(0)
  const main = useRef<HTMLElement>(null)

  const prepareNavigation = useCallback(() => {
    navigationVersion.current++
    if (temporary.current) {
      void endTemporary()
      setHomeDraft(value => value + 1)
    }
    setDrawer(false)
    setRailMenu(undefined)
    setSearch(false)
  }, [endTemporary])

  useLayoutEffect(() => {
    if (managementOpen) prepareNavigation()
  }, [managementOpen, prepareNavigation])

  const showingSpaces = !!spaceRoute
  useLayoutEffect(() => {
    if ((showingSpaces || moduleOpen) && temporary.current) prepareNavigation()
  }, [showingSpaces, moduleOpen, prepareNavigation])

  function openSpace(route: KnowledgeRoute = {}) {
    if (viewer.id && !viewer.close()) return false
    if (spaceRoute && knowledgePath(route) !== knowledgePath(spaceRoute) && !confirmKnowledgeNavigation()) return false
    prepareNavigation()
    updateSpaceRoute(route)
    return true
  }

  function choose(next: WorkspacePage, id = '', opening?: Conversation) {
    if (spaceRoute && !confirmKnowledgeNavigation()) return false
    if (viewer.id && !viewer.close()) return false
    prepareNavigation()
    if (managementOpen) openWorkspace()
    if (spaceRoute) updateSpaceRoute()
    if (moduleOpen) updateModuleRoute()
    setPage(next)
    if (next === 'chat') {
      openChat(id, opening)
      if (!id) setHomeDraft(value => value + 1)
    }
    return true
  }

  function focusPageHeading() {
    requestAnimationFrame(() => main.current?.querySelector<HTMLElement>('.page-content h1')?.focus({preventScroll:true}))
  }

  function prepareManagementNavigation() {
    if (spaceRoute && !confirmKnowledgeNavigation()) return false
    if (viewer.id && !viewer.suspend()) return false
    prepareNavigation()
    return true
  }

  function openSetting(value: SettingsSection, device?: DeviceReference) {
    if (!prepareManagementNavigation()) return
    openSettings(value, device)
    if (!device) focusPageHeading()
  }

  function openManagement(value: AdminSection) {
    if (!prepareManagementNavigation()) return
    openAdmin(value)
    if (admin === value) focusPageHeading()
  }

  function returnToApp() {
    prepareNavigation()
    leaveManagement()
    viewer.restore()
    requestAnimationFrame(() => {
      (mobile || !sidebar ? navButton : profileButton).current?.focus({preventScroll:true})
    })
  }

  function openModule(section: string, params?: Record<string, string>) {
    if (viewer.id && !viewer.close()) return false
    if (spaceRoute && !confirmKnowledgeNavigation()) return false
    prepareNavigation()
    updateModuleRoute(section, params)
    if (drawer) requestAnimationFrame(() => navButton.current?.focus())
    return true
  }

  function openSchedule() {
    if (page !== 'schedule') choose('schedule')
    else setDrawer(false)
  }

  function openLibrary(section: 'files' | 'shared') {
    if (section === 'shared') {
      if (spaceRoute && !confirmKnowledgeNavigation()) return false
      prepareNavigation()
      updateSharedStorage()
      return true
    }
    return openSpace()
  }

  function openLibraryFolder(id: string) {
    if (!libraryFileID(id)) return
    const samePage = location.pathname === knowledgePath({})
    if (!openLibrary('files')) return
    const url = new URL(location.href)
    url.searchParams.set('folder', id)
    if (url.href !== location.href) history[samePage ? 'pushState' : 'replaceState'](history.state, '', url)
    setSearchFolderVersion(version => version + 1)
  }

  const openFolderEvent = useEffectEvent((event: globalThis.Event) => {
    const id = (event as CustomEvent<string>).detail
    if (id) openLibraryFolder(id)
  })
  useEffect(() => {
    const open = (event: globalThis.Event) => openFolderEvent(event)
    window.addEventListener('clara:open-folder', open)
    return () => window.removeEventListener('clara:open-folder', open)
  }, [])

  function destination(id:Destination) {
    if (destinations[id]) openModule(destinations[id].routes[0])
    else if (id === 'schedule') {
      if (!viewer.id || viewer.close()) openSchedule()
    } else if (id === 'files') openLibrary(id)
  }

  return {
    main, searchFolderVersion, choose, openSpace, openSetting, openManagement, returnToApp,
    openModule, openLibrary, openLibraryFolder, destination,
  }
}
