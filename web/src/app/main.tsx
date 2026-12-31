import { t } from '../shared/i18n'
import { notifyLibraryChanged } from '../features/library/library-nodes'
import { refreshKnowledgeDirectory } from '../features/knowledge/knowledge-data'
import { usePageChange, usePageConnection } from '../shared/api/page-events'
import { useLayoutEffect } from 'react'
import { applyLocale, browserLocale } from '../shared/i18n/locale'
import { PreferencesProvider } from '../shared/preferences/preferences'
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
  usePageConnection(account?.id)
  usePageChange(['library', 'sharing'], () => {
    notifyLibraryChanged()
    refreshKnowledgeDirectory()
  }, !!account)
  usePageChange('billing', () => window.dispatchEvent(new Event('billing-changed')), !!account)
  const {
    path, setPath, inviteToken, workspaceHash, inAdmin, section, settings, sharedRoute, spaceRoute,
    navigateManagement, returnToWorkspace, leaveManagement, updateSpaceRoute, updateSharedStorage,
    updateCalendarRoute, updateWorkspace,
  } = useAppNavigation(account)

  useLayoutEffect(() => {
    if (!account) applyLocale(browserLocale())
  }, [account?.id])

  if (restoreFailure) return <main className="login">
    <section className="login-card" aria-busy={loading}>
      <ClaraMark />
      <h1>{pendingGrant.current ? t('app.linkFailed') : t('app.restoreFailed')}</h1>
      {restoreNotice && <p role="alert" className="error">{restoreNotice}</p>}
      {!disconnected && <button type="button" className="primary" disabled={loading} onClick={retryRestore}>
        {loading ? t('app.retrying') : t('common.retry')}
      </button>}
      {restoreNotice && <button type="button" className="chip" disabled={loading} onClick={switchAccount}>{t('app.switchAccount')}</button>}
    </section>
  </main>
  if (loading) return <main className="login" aria-busy="true"><ClaraMark /></main>
  if (canonicalPagePath(path) === appPages.shareInvite) {
    const landing = <ShareLanding key={`${inviteToken ?? ''}:${account?.id ?? ''}`}
      token={inviteToken} identity={account ? accountNameWithIdentity(account) : undefined}
      login={<Login onLogin={signedIn} notice={linkError} inviteToken={inviteToken} initialMfaChallenge={pendingMfa.current}
        cancelInitialMfa={() => { pendingMfa.current = null }} />}
      open={destination => {
        history.replaceState({workspaceHash: workspaceHash.current}, '', destination)
        setPath(destination)
      }}
      onUnauthenticated={reason => {
        sessionStorage.removeItem(tokenKey)
        localStorage.removeItem(tokenKey)
        setLinkError(reason)
        setAccount(undefined)
      }} />
    return account ? <PreferencesProvider key={account.id} account={account.id}>{landing}</PreferencesProvider> : landing
  }
  if (!account) return <Login onLogin={signedIn} notice={linkError} initialMfaChallenge={pendingMfa.current}
    cancelInitialMfa={() => { pendingMfa.current = null }} />
  if (canonicalPagePath(path) === appPages.desktopAuthorize) return <PreferencesProvider key={account.id} account={account.id}>
    <DesktopAuthorization identity={accountNameWithIdentity(account)} mark={<ClaraMark />} />
  </PreferencesProvider>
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
