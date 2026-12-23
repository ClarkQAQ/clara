import { t } from '../../shared/i18n'
import React, { lazy, Suspense, useState } from 'react'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { settingsPageSection } from '../../features/settings/settings-route'
import { AutomationsPage } from '../../features/automations/automations'
import { useAutomations, type AutomationDraft } from '../../features/automations/use-automations'
import { TrashPage } from '../../features/library/assets/trash-page'
import { SharedStoragePage } from '../../features/sharing/storage-sharing'
import { KnowledgeChatTargetContext } from '../../features/knowledge/dock/knowledge-chat-context'
import { LibraryHistory, type LibraryPages } from '../../features/library/browser/library-pages'
import { LibraryBrowser } from '../../features/library/library-browser'
import { LibraryFileView } from '../../features/library/viewer/library-file-view'
import type { CalendarView } from '../../features/calendar/calendar-date'
import type { ComposerLibrarySelection } from '../../features/chat/composer/attachments/composer-library'
import type { useConversationWorkspace } from '../../features/chat/timeline/conversation-activity'
import { BillingPage, SettingsPage } from '../../features/settings/settings-page'
import { ArchivedChats } from '../../features/settings/archived-chats'
import type { useWorkspaceDock } from './use-workspace-dock'
import type { ShellProps, Page, useWorkspaceNavigation } from './use-workspace-navigation'

const AdminPage = lazy(() => import('../../features/admin/admin').then(module => ({default: module.AdminPage})))
const KnowledgeSpaceView = lazy(() => import('../../features/knowledge/knowledge-spaces').then(module => ({default:module.KnowledgeSpaceView})))
const CalendarPage = lazy(() => import('../../features/calendar/calendar').then(module => ({default:module.CalendarPage})))

export function WorkspacePages({shell, routes, dockState, page, showPlans, setShowPlans, planName, viewPlans,
  taskDraft, setTaskDraft, logout, startLibraryChat, workspace}: {
  shell: ShellProps
  routes: ReturnType<typeof useWorkspaceNavigation>
  dockState: ReturnType<typeof useWorkspaceDock>
  page: Page
  showPlans: boolean
  setShowPlans: (show: boolean) => void
  planName?: string
  viewPlans?: () => void
  taskDraft?: AutomationDraft
  setTaskDraft: React.Dispatch<React.SetStateAction<AutomationDraft | undefined>>
  logout: (revoked?: boolean) => Promise<void>
  startLibraryChat: (selection: ComposerLibrarySelection) => void
  workspace: ReturnType<typeof useConversationWorkspace>
}) {
  const {account, setAccount, admin, settings, openSettings, spaceRoute, sharedRoute, updateSharedStorage,
    calendarSection, securityReturn, consumeSecurityReturn} = shell
  const {searchFolderVersion, openLibrary, openSpace, openCalendar, choose} = routes
  const {setKnowledgeTarget, viewer, fileReferences} = dockState
  const {conversations} = workspace
  const report = useErrorReporter()
  const libraryHistory = React.useMemo(() => new Map<string, LibraryPages>(), [account.id])
  const [scheduleID, setScheduleID] = useState('')
  const [calendarDate, setCalendarDate] = useState<string>()
  const [calendarView, setCalendarView] = useState<CalendarView>('month')
  const schedule = useAutomations(page === 'schedule', id => setScheduleID(current => current === id ? '' : current))

  return <>
    {showPlans && <Suspense><BillingPage close={() => setShowPlans(false)} /></Suspense>}
    {admin && <Suspense fallback={<section className="page-content settings-content admin-content" role="status">{t('app.loadingAdmin')}</section>}><AdminPage section={admin} currentAccount={account.id} onAccount={setAccount} /></Suspense>}
    {settings && settings !== 'archive' && <SettingsPage key={settingsPageSection(settings)} section={settings} openFiles={() => openLibrary('files')} report={report}
      subscriptionName={planName}
      account={account} openSetting={openSettings} updateAccount={setAccount} revokeCurrent={logout}
      securityReturn={securityReturn} consumeSecurityReturn={consumeSecurityReturn} />}
    {page === 'spaces' && spaceRoute && !spaceRoute.pageId && !spaceRoute.view && <section className="library-workspace">
      <LibraryHistory value={libraryHistory}>
        {sharedRoute ? <SharedStoragePage navigate={openSpace} startChat={startLibraryChat} accountId={account.id} entryId={sharedRoute.entryId} openEntry={updateSharedStorage} returnToLibrary={() => openSpace()} /> :
          <LibraryBrowser accountId={account.id} key={searchFolderVersion}
            navigate={openSpace} trash={()=>openSpace({view:'trash'})}
            openShared={() => openLibrary('shared')} startChat={startLibraryChat} />}
      </LibraryHistory>
    </section>}
    {page === 'spaces' && spaceRoute?.view === 'trash' && <TrashPage returnToLibrary={() => openSpace()} />}
    {page === 'spaces' && spaceRoute && (spaceRoute.pageId || spaceRoute.view === 'search') && <Suspense fallback={<section className="workspace-page" role="status">{t('app.loadingLibrary')}</section>}>
      <KnowledgeChatTargetContext value={setKnowledgeTarget}><KnowledgeSpaceView route={spaceRoute} navigate={openSpace} accountId={account.id} /></KnowledgeChatTargetContext>
    </Suspense>}
    {page==='schedule' && (
      <AutomationsPage viewPlans={viewPlans} item={schedule.items.find(item=>item.id===scheduleID)} draft={taskDraft}
        edit={setTaskDraft} close={()=>setTaskDraft(undefined)} pick={setScheduleID} store={schedule} />)}
    {page==='calendar' && calendarSection && <Suspense fallback={<section className="workspace-page" role="status">{t('common.loading')}</section>}>
      <CalendarPage date={calendarDate} select={setCalendarDate} view={calendarView}
        setView={setCalendarView} section={calendarSection} choose={openCalendar} />
    </Suspense>}
    {settings === 'archive' && <ArchivedChats conversations={conversations} open={id => choose('chat', id)} report={report} />}
    {viewer.id && <LibraryFileView key={viewer.id} accountId={account.id} viewer={{...viewer,...fileReferences}} openChat={id=>choose('chat',id)}/>}
  </>
}
