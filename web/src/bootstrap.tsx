import { createRoot } from 'react-dom/client'
import { browserToken } from './account'
import { readSecurityReturn } from './account-security-auth'
import { pendingAdminLogin } from './admin-route'
import { tokenKey } from './api'
import { nativeDesktop } from './desktop-api'
import { restoreDesktopAuthorization } from './desktop-auth'
import { ErrorProvider } from './error-provider'
import { reasonMessage } from './errors'
import { Application } from './main'
import { ServerStatusProvider } from './server-status'
import { shareInvitePath, takeShareLoginReturn } from './share-route'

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
if (shareReturn) {
  if (!initialAuthError) {
    sessionStorage.removeItem(tokenKey)
    browserToken()
  }
  sessionStorage.removeItem(pendingAdminLogin)
  history.replaceState(history.state, '', shareInvitePath(shareReturn))
} else if (loginGrant) history.replaceState(null, '', location.pathname + location.search)
else if (initialAuthError) {
  loginHash.delete('auth-error')
  const remainingHash = loginHash.toString()
  history.replaceState(history.state, '', location.pathname + location.search + (remainingHash ? '#' + remainingHash : ''))
  sessionStorage.removeItem(pendingAdminLogin)
}

createRoot(document.getElementById('root')!).render(
  <ErrorProvider>
    <ServerStatusProvider credentials={nativeDesktop ? 'same-origin' : 'omit'}>
      <Application loginGrant={loginGrant} initialAuthError={initialAuthError} initialSecurityReturn={readSecurityReturn()} />
    </ServerStatusProvider>
  </ErrorProvider>,
)
