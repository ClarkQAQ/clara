import { usePageRevision } from '../../../web/src/shared/api/page-events'
import { webTimeouts } from '../../../web/src/shared/api/timeouts'
import { t } from '../../../web/src/shared/i18n'
import { useCallback, useEffect, useRef, useState } from 'react'
import { Code, ConnectError } from '@connectrpc/connect'
import { refreshLimits } from '../../../web/src/shared/api/limits'
import { acceptBrowserSession } from './accept-session'
import { api, loadWebTimeouts } from '../../../web/src/shared/api/api'
import { tokenKey, pendingOIDCTokenKey, sessionToken, sessionTokenStorage } from './browser-session'
import { useErrorReporter } from '../../../web/src/shared/errors/error-provider'
import { DisplayError, errorMessage, errorReason, isCanceled, reasonMessage } from '../../../web/src/shared/errors/errors'
import type { Account } from '../../../web/src/rpc/cloud/v1/accounts_pb'
import type { SecurityReturn } from './account-security-auth'
import { usePwaUpdateGuard } from '../../../web/src/app/pwa/pwa-context'
import { useServerStatus } from '../../../web/src/shared/api/server-status'
import { isConnectionFailure, useRetryOnReconnect } from './use-retry-on-reconnect'

export type AppStartup = {
  loginGrant: string | null
  oidcToken: string | null
  initialAuthError: string
  initialSecurityReturn: SecurityReturn | undefined
  initialMfaChallenge: string | null
}

export function useSession({loginGrant, oidcToken, initialAuthError, initialSecurityReturn, initialMfaChallenge}: AppStartup) {
  const [account, setAccount] = useState<Account>()
  const [securityReturn, setSecurityReturn] = useState(initialSecurityReturn)
  const consumeSecurityReturn = useCallback(() => setSecurityReturn(undefined), [])
  const [loading, setLoading] = useState(() => !initialMfaChallenge && (!!sessionToken() || !!loginGrant || !!oidcToken))
  const report = useErrorReporter()
  const {status: serverStatus, retry: probeServer} = useServerStatus()
  const [attempt, setAttempt] = useState(0)
  const [restoreFailure, setRestoreFailure] = useState<
    'connection' | 'request' | 'nostr_admission_denied' | 'nostr_admission_unavailable' | 'nostr_disabled'
  >()
  const pendingGrant = useRef(loginGrant)
  const pendingOIDC = useRef(oidcToken)
  const pendingMfa = useRef(initialMfaChallenge)
  const clearPendingOIDC = useCallback(() => {
    pendingOIDC.current = null
    sessionStorage.removeItem(pendingOIDCTokenKey)
  }, [])
  usePwaUpdateGuard({busy: loading, dirty: !!restoreFailure && !!(pendingGrant.current || pendingOIDC.current), autoBlocked: !account})
  const [linkError, setLinkError] = useState<unknown>(initialAuthError)
  const disconnected = serverStatus === 'offline' || serverStatus === 'unreachable'
  const restoreNotice = restoreFailure?.startsWith('nostr_') ? reasonMessage(restoreFailure) : undefined

  const retryRestore = useCallback(() => {
    setLoading(true)
    setAttempt(value => value + 1)
  }, [])

  const profile = usePageRevision('profile', !!account)
  useEffect(() => {
    if (!profile || !account?.id) return
    const controller = new AbortController()
    void api.getAccount({}, {signal: controller.signal}).then(({account: current}) => {
      if (!controller.signal.aborted && current?.id === account.id) setAccount(current)
    }).catch(reason => {
      if (!isCanceled(reason) && !isConnectionFailure(reason)) report(reason)
    })
    return () => controller.abort()
  }, [profile, account?.id, report])

  const config = usePageRevision('config', !!account)
  useEffect(() => {
    if (!account?.id) return
    const controller = new AbortController()
    void refreshLimits(controller.signal).catch(reason => {
      if (!isCanceled(reason) && !isConnectionFailure(reason)) report(reason)
    })
    return () => controller.abort()
  }, [account?.id, report, config])

  function switchAccount() {
    try {
      sessionStorage.removeItem(tokenKey)
      localStorage.removeItem(tokenKey)
      pendingGrant.current = null
      clearPendingOIDC()
      setLinkError('')
      setRestoreFailure(undefined)
    } catch (reason) {
      report(reason)
    }
  }

  useRetryOnReconnect(!loading && restoreFailure === 'connection' && !pendingGrant.current, retryRestore)
  useEffect(() => {
    if (!loading) return
    const controller = new AbortController()
    const grant = pendingGrant.current
    const oidc = pendingOIDC.current
    const storage = sessionTokenStorage()
    const token = storage.getItem(tokenKey)
    let superseded = false
    function current() {
      if (controller.signal.aborted) return false
      if (sessionTokenStorage() !== storage || storage.getItem(tokenKey) !== token) {
        superseded = true
        pendingGrant.current = null
        setAttempt(value => value + 1)
        return false
      }
      return true
    }
    async function restore() {
      try {
        await loadWebTimeouts()
        if (!current()) return
        const options = {signal: controller.signal, timeoutMs: webTimeouts.http_timeout}
        if (oidc) {
          const account = await acceptBrowserSession(oidc, controller.signal)
          if (controller.signal.aborted) return
          clearPendingOIDC()
          setAccount(account)
          setRestoreFailure(undefined)
          return
        }
        const result = grant
          ? await api.redeemLoginLink({grant}, options)
          : await api.getAccount({}, options)
        if (!current()) return
        if (!result.account) throw new DisplayError(() => t('auth.loadFailed'))
        if ('token' in result) sessionStorage.setItem(tokenKey, result.token)
        setAccount(result.account)
        setRestoreFailure(undefined)
      } catch (reason) {
        if (oidc ? controller.signal.aborted : !current()) return
        const code = errorReason(reason)
        if (code === 'nostr_admission_denied' || code === 'nostr_admission_unavailable' || code === 'nostr_disabled') {
          setRestoreFailure(code)
        } else if (ConnectError.from(reason).code === Code.Unauthenticated) {
          if (oidc) {
            clearPendingOIDC()
            const fallback = localStorage.getItem(tokenKey)
            if (fallback && fallback !== oidc) {
              superseded = true
              setAttempt(value => value + 1)
              return
            }
            setLinkError('oidc_sign_in_failed')
          } else {
            if (!grant) storage.removeItem(tokenKey)
            setLinkError(grant ? 'login_link_invalid' : reason)
          }
          setRestoreFailure(undefined)
        } else {
          const connectionFailure = isConnectionFailure(reason)
          setRestoreFailure(connectionFailure ? 'connection' : 'request')
          if (connectionFailure) probeServer()
          else if (!isCanceled(reason)) report(reason)
        }
      } finally {
        if (!controller.signal.aborted && !superseded) setLoading(false)
      }
    }
    void restore()
    return () => controller.abort()
  }, [attempt, clearPendingOIDC, probeServer, report])

  function signedIn(value: Account) {
    pendingMfa.current = null
    setLinkError('')
    setAccount(value)
    consumeSecurityReturn()
  }

  return {
    account, setAccount, securityReturn, consumeSecurityReturn, loading, restoreFailure, pendingGrant,
    restoreNotice, disconnected, retryRestore, switchAccount, pendingMfa, setLinkError, signedIn,
    linkError: linkError === 'login_link_invalid' ? t('auth.invalidLink')
      : typeof linkError === 'string' ? reasonMessage(linkError) ?? '' : errorMessage(linkError),
  }
}
