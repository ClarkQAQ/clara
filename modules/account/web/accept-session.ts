import { api } from '../../../web/src/shared/api/api'
import { webTimeouts } from '../../../web/src/shared/api/timeouts'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import { t } from '../../../web/src/shared/i18n'
import { storeBrowserSession } from './browser-session'

export function acceptBrowserSession(token: string, signal?: AbortSignal) {
  return storeBrowserSession(token, async candidate => {
    const {account} = await api.getAccount({}, {signal, timeoutMs: webTimeouts.http_timeout, headers: {Authorization: 'Bearer ' + candidate}})
    if (!account) throw new DisplayError(() => t('auth.loadFailed'))
    return account
  }, signal)
}
