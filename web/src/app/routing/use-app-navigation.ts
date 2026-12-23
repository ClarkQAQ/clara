import { t } from '../../shared/i18n'
import { useEffect, useRef, useState } from 'react'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { DisplayError } from '../../shared/errors/errors'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'
import { isManagementPath, settingsPath, settingsSection, workspaceReturnPath } from '../../features/settings/settings-route'
import { adminPath, adminSection, rememberedAdminSection } from '../../features/admin/admin-route'
import { appPages, canonicalPagePath } from './app-routes'
import { shareInviteToken, sharedStoragePath, sharedStorageRoute } from '../../features/sharing/share-route'
import { confirmKnowledgeNavigation, knowledgePath, knowledgeRoute, type KnowledgeRoute } from '../../features/knowledge/knowledge-route'
import { calendarPath, type CalendarSection } from '../../features/calendar/calendar-route'
import { conversationHash } from '../../features/chat/messages/inline-reference'

export function useAppNavigation(account?: Account) {
  const report = useErrorReporter()
  const [path, setPath] = useState(() => location.pathname)
  const [inviteToken, setInviteToken] = useState(() => shareInviteToken(location.pathname, location.hash))
  const activePath = useRef(path)
  activePath.current = path
  const savedHash = location.pathname === appPages.home ? location.hash : history.state?.workspaceHash
  const workspaceHash = useRef(typeof savedHash === 'string' && savedHash.startsWith('#chat=') ? savedHash : '')
  const section = adminSection(path)
  const settings = settingsSection(path)
  const sharedRoute = sharedStorageRoute(path)
  const spaceRoute = sharedRoute ? {} : knowledgeRoute(path)
  const adminRequested = canonicalPagePath(path) === appPages.admin || section !== undefined
  const inAdmin = !!account?.admin && adminRequested

  function navigateManagement(destination: string, replace = false) {
    if (location.pathname + location.search !== destination) {
      const workspaceReturn = isManagementPath(location.pathname) ? workspaceReturnPath(history.state?.workspaceReturn, location.origin)
        : location.pathname + location.search + location.hash
      const state = {workspaceHash: workspaceHash.current, workspaceReturn}
      if (replace) history.replaceState(state, '', destination)
      else history.pushState(state, '', destination)
    }
    setPath(location.pathname)
  }

  function returnToWorkspace(replace = false) {
    const destination = appPages.home + workspaceHash.current
    if (replace) history.replaceState(null, '', destination)
    else history.pushState(null, '', destination)
    setPath(appPages.home)
  }

  function leaveManagement() {
    const destination = workspaceReturnPath(history.state?.workspaceReturn, location.origin)
    if (!destination) return returnToWorkspace()
    history.pushState({workspaceHash: workspaceHash.current}, '', destination)
    setPath(location.pathname)
  }

  function updateSpaceRoute(route?: KnowledgeRoute) {
    if (!route) returnToWorkspace()
    else {
      const destination = knowledgePath(route)
      if (location.pathname !== destination) history.pushState({workspaceHash: workspaceHash.current}, '', destination)
      setPath(destination)
    }
  }

  function updateSharedStorage(entryId?: string) {
    const destination = sharedStoragePath(entryId)
    if (canonicalPagePath(location.pathname) !== destination) {
      history.pushState({workspaceHash: workspaceHash.current}, '', destination)
    }
    setPath(destination)
  }

  function updateCalendarRoute(section?: CalendarSection) {
    if (!section) returnToWorkspace()
    else {
      const destination = calendarPath(section)
      if (canonicalPagePath(location.pathname) !== destination) history.pushState({workspaceHash: workspaceHash.current}, '', destination)
      setPath(destination)
    }
  }

  function updateWorkspace(id: string) {
    workspaceHash.current = conversationHash(id)
    if (location.pathname === appPages.home) history.replaceState(history.state, '', appPages.home + location.search + workspaceHash.current)
    else history.replaceState({...history.state, workspaceHash: workspaceHash.current}, '', location.href)
  }

  useEffect(() => {
    function restoreLocation() {
      const previous = activePath.current
      if (previous !== location.pathname && knowledgeRoute(previous)?.pageId && !confirmKnowledgeNavigation()) {
        history.pushState({workspaceHash:workspaceHash.current}, '', previous)
        return
      }
      if (location.pathname === appPages.home && location.hash !== workspaceHash.current) {
        history.replaceState(history.state, '', appPages.home + location.search + workspaceHash.current)
      }
      setPath(location.pathname)
      setInviteToken(shareInviteToken(location.pathname, location.hash))
    }
    function restoreInviteHash() {
      if (canonicalPagePath(location.pathname) === appPages.shareInvite) {
        setInviteToken(shareInviteToken(location.pathname, location.hash))
      }
    }
    window.addEventListener('popstate', restoreLocation)
    window.addEventListener('hashchange', restoreInviteHash)
    return () => {
      window.removeEventListener('popstate', restoreLocation)
      window.removeEventListener('hashchange', restoreInviteHash)
    }
  }, [])

  useEffect(() => {
    if (canonicalPagePath(path) === appPages.legacySecurityApiKey) navigateManagement(settingsPath('security'), true)
  }, [path])

  useEffect(() => {
    if (!account || !adminRequested) return
    if (!account.admin) {
      returnToWorkspace(true)
      report(new DisplayError(() => t('app.adminRequired')))
    } else if (section) {
      localStorage.setItem('clara.admin.last', section)
    } else {
      navigateManagement(adminPath(rememberedAdminSection()), true)
    }
  }, [account, path])

  return {
    path, setPath, inviteToken, workspaceHash, inAdmin, section, settings, sharedRoute, spaceRoute,
    navigateManagement, returnToWorkspace, leaveManagement, updateSpaceRoute, updateSharedStorage,
    updateCalendarRoute, updateWorkspace,
  }
}
