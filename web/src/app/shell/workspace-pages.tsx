import { t } from '../../shared/i18n'
import React, { lazy, Suspense, useState } from 'react'
import { useErrorReporter } from '../../shared/errors/error-provider'
import { settingsPageSection } from '@clara/settings/web/settings-route'
import { AutomationsPage } from '@clara/automation/web/modules.gen'
import { useAutomations, type AutomationDraft } from '@clara/automation/web/use-automations'
import { TrashPage } from '@clara/storage/web/assets/trash-page'
import { SharedStoragePage } from '@clara/sharing/web/storage-sharing'
import { KnowledgeChatTargetContext } from '@clara/knowledge/web/dock/knowledge-chat-context'
import { LibraryHistory, type LibraryPages } from '@clara/storage/web/browser/library-pages'
import { LibraryBrowser } from '@clara/storage/web/library-browser'
import { LibraryFileView } from '@clara/storage/web/viewer/library-file-view'
import { ModulePages } from './module-pages'
import type { ComposerLibrarySelection } from '@clara/chat/web/composer/attachments/composer-library'
import type { useConversationWorkspace } from '@clara/chat/web/timeline/conversation-activity'
import { BillingPage, SettingsPage } from '@clara/settings/web/settings-page'
import { ArchivedChats } from '@clara/settings/web/archived-chats'
import type { useWorkspaceDock } from './use-workspace-dock'
import type { ShellProps, Page, useWorkspaceNavigation } from './use-workspace-navigation'

const AdminPage = lazy(() => import('@clara/admin/web/admin').then(module => ({default: module.AdminPage})))
const KnowledgeSpaceView = lazy(() => import('@clara/knowledge/web/knowledge-spaces').then(module => ({default:module.KnowledgeSpaceView})))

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
    moduleSection, securityReturn, consumeSecurityReturn} = shell
  const {searchFolderVersion, openLibrary, openSpace, openModule, choose} = routes
  const {setKnowledgeTarget, viewer, fileReferences} = dockState
  const {conversations} = workspace
  const report = useErrorReporter()
  const libraryHistory = React.useMemo(() => new Map<string, LibraryPages>(), [account.id])
  const [scheduleID, setScheduleID] = useState('')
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
    <KnowledgeChatTargetContext value={setKnowledgeTarget}><ModulePages path={shell.modulePathname} section={page === 'module' ? moduleSection : undefined} navigate={openModule} account={account} /></KnowledgeChatTargetContext>
    {settings === 'archive' && <ArchivedChats conversations={conversations} open={id => choose('chat', id)} report={report} />}
    {viewer.id && <LibraryFileView key={viewer.id} accountId={account.id} viewer={{...viewer,...fileReferences}} openChat={id=>choose('chat',id)}/>}
  </>
}
