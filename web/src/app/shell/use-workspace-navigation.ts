import React, { useCallback, useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from 'react'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'
import type { Conversation } from '../../rpc/cloud/v1/conversations_pb'
import type { SecurityReturn } from '../../features/auth/account-security-auth'
import type { SettingsSection } from '../../features/settings/settings-route'
import type { AdminSection } from '../../features/admin/admin-route'
import type { SharedStorageRoute } from '../../features/sharing/share-route'
import { confirmKnowledgeNavigation, knowledgePath, type KnowledgeRoute } from '../../features/knowledge/knowledge-route'
import type { useLibraryViewer } from '../../features/library/viewer/use-library-viewer'
import { libraryFileID } from '../../features/library/library-id'
import type { Destination } from './sidebar-destination-preferences'
import type { CalendarSection } from '../../features/calendar/calendar-route'
import type { DeviceReference } from '../../features/chat/composer/editor/composer-content'
import type { useNavigationDrawer } from './use-navigation-drawer'
import type { useTemporaryChat } from '../../features/chat/use-temporary-chat'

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
  calendarSection?: CalendarSection
  updateCalendarRoute: (section?: CalendarSection) => void
  securityReturn?: SecurityReturn
  consumeSecurityReturn: () => void
}

export type WorkspacePage = 'chat' | 'schedule'
export type Page = WorkspacePage | 'spaces' | 'calendar' | 'settings' | 'admin'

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
    spaceRoute, updateSpaceRoute, calendarSection, updateCalendarRoute, updateSharedStorage} = props
  const {drawer, sidebar, mobile, setDrawer, setRailMenu, setSearch, navButton, profileButton} = navigation
  const {temporary, endTemporary} = session
  const calendarOpen = calendarSection !== undefined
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
    if ((showingSpaces || calendarOpen) && temporary.current) prepareNavigation()
  }, [showingSpaces, calendarOpen, prepareNavigation])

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
    if (calendarOpen) updateCalendarRoute()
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

  function openCalendar(section: CalendarSection = 'reminders') {
    if (viewer.id && !viewer.close()) return false
    if (spaceRoute && !confirmKnowledgeNavigation()) return false
    prepareNavigation()
    if (section !== calendarSection) updateCalendarRoute(section)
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
    if (id === 'reminders') openCalendar('reminders')
    else if (id === 'schedule') {
      if (!viewer.id || viewer.close()) openSchedule()
    } else openLibrary(id)
  }

  return {
    main, searchFolderVersion, choose, openSpace, openSetting, openManagement, returnToApp,
    openCalendar, openLibrary, openLibraryFolder, destination,
  }
}
