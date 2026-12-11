import { createRoot } from 'react-dom/client'
import { readSecurityReturn } from './account-security-auth'
import { pendingManagementLogin } from './admin-route'
import { tokenKey } from './api'
import { isMfaChallenge, pendingOIDCTokenKey } from './browser-session'
import { restoreDesktopAuthorization } from './desktop-auth'
import { ErrorProvider } from './error-provider'
import { reasonMessage } from './errors'
import { Application } from './main'
import { ServerStatusProvider } from './server-status'
import { shareInvitePath, takeShareLoginReturn } from './share-route'
import { isManagementPath } from './settings-route'

document.documentElement.dataset.theme = localStorage.getItem('clara.theme') || 'dark'
document.documentElement.dataset.accent = localStorage.getItem('clara.accent') || 'pink'

const viewport = window.visualViewport
if (viewport) {
  const updateViewport = () => {
    if (viewport.scale === 1 && viewport.height < window.innerHeight) {
      document.documentElement.style.setProperty('--visible-height', viewport.height + 'px')
    } else {
      document.documentElement.style.removeProperty('--visible-height')
    }
  }
  viewport.addEventListener('resize', updateViewport)
  updateViewport()
}

const shareReturn = takeShareLoginReturn()
if (!shareReturn) restoreDesktopAuthorization()
const loginHash = new URLSearchParams(location.hash.slice(1))
const loginGrant = loginHash.get('login-link')
const authFailure = loginHash.get('auth-error')
const initialAuthError = authFailure === 'oidc_sign_in_failed' ? reasonMessage(authFailure) ?? '' : ''
const auth = loginHash.get('auth')
const oidcReturn = !loginGrant && !initialAuthError && auth && /^[0-9a-f]{64}$/.test(auth) ? auth : null
const challenge = loginHash.get('mfa')
const initialMfaChallenge = !loginGrant && !initialAuthError && !oidcReturn && isMfaChallenge(challenge) ? challenge : null
if (oidcReturn) sessionStorage.setItem(pendingOIDCTokenKey, oidcReturn)
else if (loginGrant || initialAuthError || initialMfaChallenge) sessionStorage.removeItem(pendingOIDCTokenKey)
const oidcToken = sessionStorage.getItem(pendingOIDCTokenKey)
if (shareReturn) {
  if (!initialAuthError) sessionStorage.removeItem(tokenKey)
  sessionStorage.removeItem(pendingManagementLogin)
  history.replaceState(history.state, '', shareInvitePath(shareReturn))
} else if (loginGrant) {
  history.replaceState(null, '', location.pathname + location.search)
} else if (oidcReturn || initialMfaChallenge) {
  const managementPath = sessionStorage.getItem(pendingManagementLogin)
  sessionStorage.removeItem(pendingManagementLogin)
  history.replaceState(null, '', managementPath && isManagementPath(managementPath) ? managementPath : location.pathname + location.search)
} else if (initialAuthError) {
  loginHash.delete('auth-error')
  const remainingHash = loginHash.toString()
  history.replaceState(history.state, '', location.pathname + location.search + (remainingHash ? '#' + remainingHash : ''))
  sessionStorage.removeItem(pendingManagementLogin)
}

createRoot(document.getElementById('root')!).render(
  <ErrorProvider>
    <ServerStatusProvider>
      <Application loginGrant={loginGrant} oidcToken={oidcToken} initialAuthError={initialAuthError}
        initialSecurityReturn={readSecurityReturn()} initialMfaChallenge={initialMfaChallenge} />
    </ServerStatusProvider>
  </ErrorProvider>,
)
