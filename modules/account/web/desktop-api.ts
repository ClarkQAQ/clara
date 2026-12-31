import { t } from '../../../web/src/shared/i18n'
import { apiURL, authorizedRequest } from '../../../web/src/shared/api/requests'
import { checkHttpResponse } from '../../../web/src/shared/errors/errors'

export async function authorizeDesktop(redirectURI: string, challenge: string): Promise<{code: string}> {
  const response = await authorizedRequest(apiURL('/desktop/authorize'), {
    method: 'POST',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({redirect_uri: redirectURI, code_challenge: challenge}),
  })
  return checkHttpResponse(response, () => t('auth.deviceFailed')).json()
}

export async function decideDeviceGrant(userCode: string, approve: boolean) {
  const response = await authorizedRequest(apiURL('/desktop/device/authorize'), {
    method: 'POST',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({user_code: userCode, approve}),
  })
  checkHttpResponse(response, () => t('auth.deviceFailed'))
}
