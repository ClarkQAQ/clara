import { t } from '../../../web/src/shared/i18n'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import { api } from '../../../web/src/shared/api/api'
import { settingsPath, workspaceReturnPath, type SettingsSection } from '@clara/settings/web/settings-route'

export function supportsPasskeys(origin: string) {
  return window.isSecureContext && origin === window.location.origin && !!navigator.credentials &&
    typeof window.PublicKeyCredential?.parseCreationOptionsFromJSON === 'function' &&
    typeof window.PublicKeyCredential?.parseRequestOptionsFromJSON === 'function' &&
    typeof window.PublicKeyCredential?.prototype.toJSON === 'function'
}

function credentialJSON(value: Credential | null) {
  if (!(value instanceof PublicKeyCredential)) throw new DisplayError(() => t('auth.passkey.missing'))
  return JSON.stringify(value.toJSON())
}

export async function registerPasskey(name: string) {
  const {id, optionsJson} = await api.beginPasskeyRegistration({})
  const publicKey = PublicKeyCredential.parseCreationOptionsFromJSON(JSON.parse(optionsJson))
  const credentialJson = credentialJSON(await navigator.credentials.create({publicKey}))
  return api.finishPasskeyRegistration({id, name, credentialJson})
}

export async function assertPasskey(purpose: 'login' | 'reauth') {
  const {id, optionsJson} = await (purpose === 'login' ? api.beginPasskeyLogin({}) : api.beginPasskeyReauth({}))
  const publicKey = PublicKeyCredential.parseRequestOptionsFromJSON(JSON.parse(optionsJson))
  const credentialJson = credentialJSON(await navigator.credentials.get({publicKey}))
  return {id, credentialJson}
}

export function passkeyError(reason: unknown) {
  if (!(reason instanceof DOMException)) return undefined
  if (reason.name === 'NotAllowedError' || reason.name === 'AbortError') return t('auth.passkey.timeout')
  if (reason.name === 'InvalidStateError') return t('auth.passkey.duplicate')
  if (reason.name === 'SecurityError' || reason.name === 'NotSupportedError') return t('auth.passkey.unsupported')
}

export type SecurityTask =
  | { kind: 'email' }
  | { kind: 'password-add' }
  | { kind: 'passkey-add' }
  | { kind: 'passkey-rename'; id: string }
  | { kind: 'passkey-remove'; id: string }
  | { kind: 'oidc-remove'; id: string }
  | { kind: 'oidc-link'; provider: string }
  | { kind: 'nostr-link' }
  | { kind: 'nostr-unlink' }
  | { kind: 'delete-account' }
  | { kind: 'authenticator-setup' }
  | { kind: 'authenticator-disable' }
  | { kind: 'authenticator-recovery-codes' }

const pendingVerificationKey = 'clara.account-security.verify'
const securityWorkspaceKey = 'clara.account-security.workspace'

function isSecurityTask(value: unknown): value is SecurityTask {
  if (!value || typeof value !== 'object' || !('kind' in value)) return false
  switch (value.kind) {
    case 'email':
    case 'password-add':
    case 'passkey-add':
    case 'nostr-link':
    case 'nostr-unlink':
    case 'delete-account':
    case 'authenticator-setup':
    case 'authenticator-disable':
    case 'authenticator-recovery-codes':
      return true
    case 'passkey-rename':
    case 'passkey-remove':
    case 'oidc-remove':
      return 'id' in value && typeof value.id === 'string'
    case 'oidc-link':
      return 'provider' in value && typeof value.provider === 'string'
    default:
      return false
  }
}

export type SecurityReturn = {
  status: 'linked' | 'link-error' | 'link-conflict' | 'verified' | 'verify-error'
  pending?: { accountID: string; task: SecurityTask }
}

function securityResultPage(task?: SecurityTask): SettingsSection {
  switch (task?.kind) {
    case 'delete-account':
    case 'email':
      return 'account'
    case 'passkey-add':
    case 'passkey-rename':
    case 'passkey-remove':
      return 'securityPasskeys'
    default:
      return 'security'
  }
}

export function readSecurityReturn(): SecurityReturn | undefined {
  const status = new URLSearchParams(location.hash.slice(1)).get('account-security')
  if (status !== 'linked' && status !== 'link-error' && status !== 'link-conflict' && status !== 'verified' && status !== 'verify-error') return
  const workspaceReturn = workspaceReturnPath(sessionStorage.getItem(securityWorkspaceKey), location.origin)
  sessionStorage.removeItem(securityWorkspaceKey)
  const workspaceHash = workspaceReturn ? new URL(workspaceReturn, location.origin).hash : history.state?.workspaceHash
  const saved = sessionStorage.getItem(pendingVerificationKey)
  sessionStorage.removeItem(pendingVerificationKey)
  let pending: SecurityReturn['pending']
  if (saved) {
    try {
      const {accountID, task} = JSON.parse(saved)
      if (typeof accountID === 'string' && isSecurityTask(task)) pending = {accountID, task}
    } catch {
      // A stale tab can contain an intent from an earlier version.
    }
  }
  history.replaceState({...history.state, workspaceReturn, workspaceHash}, '', settingsPath(securityResultPage(pending?.task)))
  return {status, pending: status === 'verified' ? pending : undefined}
}

export function openOIDC(authorizationURL: string, pending?: SecurityReturn['pending']) {
  const url = new URL(authorizationURL)
  if (url.protocol !== 'https:' && url.protocol !== 'http:') throw new DisplayError(() => t('auth.invalidProvider'))
  if (pending) sessionStorage.setItem(pendingVerificationKey, JSON.stringify(pending))
  else sessionStorage.removeItem(pendingVerificationKey)
  const workspaceReturn = workspaceReturnPath(history.state?.workspaceReturn, location.origin)
  if (workspaceReturn) sessionStorage.setItem(securityWorkspaceKey, workspaceReturn)
  else sessionStorage.removeItem(securityWorkspaceKey)
  location.assign(url)
}
