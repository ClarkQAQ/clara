import { tokenKey } from '../shared/api/browser-session'
import { accountNameWithIdentity } from '../shared/lib/account-identity'
import { deviceSettingsPath, settingsPath } from '../features/settings/settings-route'
import { AppNotices } from './shell/app-notices'
import { PwaProvider } from './pwa/pwa'
import { UploadTasksProvider } from '../features/library/uploads/upload-tasks'
import { useServerStatus } from '../shared/api/server-status'
import { adminPath, rememberedAdminSection } from '../features/admin/admin-route'
import { appPages, canonicalPagePath } from './routing/app-routes'
import { ShareLanding } from '../features/sharing/share-landing'
import { calendarSectionAt } from '../features/calendar/calendar-route'
import { DesktopAuthorization } from '../features/auth/desktop-auth'
import { ClaraMark, Login } from '../features/auth/login'
import { type AppStartup, useSession } from '../features/auth/use-session'
import { useAppNavigation } from './routing/use-app-navigation'
import { Shell } from './shell/workspace-shell'

import './styles/style.css'
import '../features/knowledge/knowledge-spaces.css'
import '../features/chat/timeline/agent-timeline.css'
import './styles/appearance.css'
import '../features/chat/composer/composer.css'
import '../features/personal-agent/clara-chat.css'
import '../features/chat/tasks/delegation.css'
import '../features/chat/temporary-chat.css'
import './shell/workspace-account.css'
import '../features/library/library-workspace.css'

function App(startup: AppStartup) {
  const {
    account, setAccount, securityReturn, consumeSecurityReturn, loading, restoreFailure, pendingGrant,
    restoreNotice, disconnected, retryRestore, switchAccount, pendingMfa, linkError, setLinkError, signedIn,
  } = useSession(startup)
  const {
    path, setPath, inviteToken, workspaceHash, inAdmin, section, settings, sharedRoute, spaceRoute,
    navigateManagement, returnToWorkspace, leaveManagement, updateSpaceRoute, updateSharedStorage,
    updateCalendarRoute, updateWorkspace,
  } = useAppNavigation(account)

  if (restoreFailure) return <main className="login">
    <section className="login-card" aria-busy={loading}>
      <ClaraMark />
      <h1>{pendingGrant.current ? '暂时无法完成链接登录' : '暂时无法恢复会话'}</h1>
      {restoreNotice && <p role="alert" className="error">{restoreNotice}</p>}
      {!disconnected && <button type="button" className="primary" disabled={loading} onClick={retryRestore}>
        {loading ? '正在重试…' : '重试'}
      </button>}
      {restoreNotice && <button type="button" className="chip" disabled={loading} onClick={switchAccount}>切换账号</button>}
    </section>
  </main>
  if (loading) return <main className="login" aria-busy="true"><ClaraMark /></main>
  if (canonicalPagePath(path) === appPages.shareInvite) return <ShareLanding key={`${inviteToken ?? ''}:${account?.id ?? ''}`}
    token={inviteToken} identity={account ? accountNameWithIdentity(account) : undefined}
    login={<Login onLogin={signedIn} notice={linkError} inviteToken={inviteToken} initialMfaChallenge={pendingMfa.current}
      cancelInitialMfa={() => { pendingMfa.current = null }} />}
    open={destination => {
      history.replaceState({workspaceHash: workspaceHash.current}, '', destination)
      setPath(destination)
    }}
    onUnauthenticated={message => {
      sessionStorage.removeItem(tokenKey)
      localStorage.removeItem(tokenKey)
      setLinkError(message)
      setAccount(undefined)
    }} />
  if (!account) return <Login onLogin={signedIn} notice={linkError} initialMfaChallenge={pendingMfa.current}
    cancelInitialMfa={() => { pendingMfa.current = null }} />
  if (canonicalPagePath(path) === appPages.desktopAuthorize) return <DesktopAuthorization identity={accountNameWithIdentity(account)} mark={<ClaraMark />} />
  return <UploadTasksProvider key={account.id}><Shell account={account} setAccount={setAccount} workspaceHash={workspaceHash.current}
      updateWorkspace={updateWorkspace} admin={inAdmin?section??rememberedAdminSection():undefined}
      openAdmin={next=>navigateManagement(adminPath(next))} settings={settings}
      openSettings={(next, device) => navigateManagement(device ? deviceSettingsPath(device) : settingsPath(next),
        settings === 'securityPassword' && next === 'security')}
      leaveManagement={leaveManagement} openWorkspace={()=>returnToWorkspace()} spaceRoute={spaceRoute} updateSpaceRoute={updateSpaceRoute}
      sharedRoute={sharedRoute} updateSharedStorage={updateSharedStorage}
      calendarSection={calendarSectionAt(path)} updateCalendarRoute={updateCalendarRoute}
      securityReturn={securityReturn} consumeSecurityReturn={consumeSecurityReturn} /></UploadTasksProvider>
}

export function Application(startup: AppStartup) {
  const {status} = useServerStatus()
  return <PwaProvider serverAvailable={status === 'reachable'}>
    <App {...startup} />
    <AppNotices />
  </PwaProvider>
}
