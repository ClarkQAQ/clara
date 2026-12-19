import { tokenKey, pendingOIDCTokenKey, isMfaChallenge } from '../../shared/api/browser-session'
import { reasonMessage } from '../../shared/errors/errors'
import { pendingManagementLogin } from '../admin/admin-route'
import { readSecurityReturn } from './account-security-auth'
import { restoreDesktopAuthorization } from './desktop-auth'
import { shareInvitePath, takeShareLoginReturn } from '../sharing/share-route'
import { managementLoginReturnPath } from '../settings/settings-route'

export function readLoginReturn() {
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
  } else if (oidcReturn || initialMfaChallenge || initialAuthError) {
    const path = managementLoginReturnPath(sessionStorage.getItem(pendingManagementLogin), !!initialAuthError)
      ?? location.pathname + location.search
    sessionStorage.removeItem(pendingManagementLogin)
    if (initialAuthError) {
      loginHash.delete('auth-error')
      const remainingHash = loginHash.toString()
      history.replaceState(history.state, '', path + (remainingHash ? '#' + remainingHash : ''))
    } else history.replaceState(null, '', path)
  }
  return {
    loginGrant, oidcToken, initialAuthError, initialMfaChallenge, initialSecurityReturn: readSecurityReturn(),
  }
}
