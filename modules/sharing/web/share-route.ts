import { appPages, canonicalPagePath, matchPageRoute } from '../../../web/src/app/routing/app-routes'
import { isMfaChallenge } from '@clara/account/web/browser-session'
import { libraryFileID } from '@clara/storage/web/library-id'

export type SharedStorageRoute = {entryId?: string}

const pendingShareLogin = 'clara.share-login'
const validToken = /^[A-Za-z0-9_-]{43}$/

export function shareInvitePath(token: string) {
  return appPages.shareInvite + '#invite=' + encodeURIComponent(token)
}

export function shareInviteToken(pathname: string, hash: string) {
  if (canonicalPagePath(pathname) !== appPages.shareInvite) return undefined
  const token = new URLSearchParams(hash.slice(1)).get('invite')
  return token && validToken.test(token) ? token : undefined
}

export function shareLoginReturnToken(pathname: string, hash: string, pending: string | null) {
  if (pathname !== appPages.home || !pending || !validToken.test(pending)) return undefined
  const params = new URLSearchParams(hash.slice(1))
  if (/^[0-9a-f]{64}$/.test(params.get('auth') ?? '') || isMfaChallenge(params.get('mfa')) ||
      params.get('auth-error') === 'oidc_sign_in_failed') return pending
}

export function rememberShareLogin(token?: string) {
  if (token && validToken.test(token)) sessionStorage.setItem(pendingShareLogin, token)
  else sessionStorage.removeItem(pendingShareLogin)
}

export function takeShareLoginReturn() {
  const token = shareLoginReturnToken(location.pathname, location.hash, sessionStorage.getItem(pendingShareLogin))
  if (token) sessionStorage.removeItem(pendingShareLogin)
  return token
}

export function sharedStoragePath(entryId?: string) {
  const id = libraryFileID(entryId)
  return id ? appPages.sharedStorageEntry.replace(':entryId', id) : appPages.sharedStorage
}

export function sharedStorageRoute(pathname: string): SharedStorageRoute | undefined {
  if (canonicalPagePath(pathname) === appPages.sharedStorage) return {}
  const entryId = matchPageRoute(pathname, appPages.sharedStorageEntry)?.entryId
  return entryId ? {entryId} : undefined
}
