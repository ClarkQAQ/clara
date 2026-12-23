import { t } from '../../shared/i18n'
import { apiURL, authorizedRequest } from '../../shared/api/requests'
import { checkHttpResponse } from '../../shared/errors/errors'

export async function authorizeDesktop(redirectURI: string, challenge: string): Promise<{code: string}> {
  const response = await authorizedRequest(apiURL('/desktop/authorize'), {
    method: 'POST',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({redirect_uri: redirectURI, code_challenge: challenge}),
  })
  return checkHttpResponse(response, () => t('auth.deviceFailed')).json()
}
