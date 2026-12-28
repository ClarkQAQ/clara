import { t } from '../i18n'
import { createClient } from '@connectrpc/connect'
import { createConnectTransport, type ConnectTransportOptions } from '@connectrpc/connect-web'
import { sessionToken, storeBrowserSession } from './browser-session'
import { DisplayError } from '../errors/errors'
import { CloudService } from '../../rpc/cloud/v1/cloud_pb'
import { apiURL } from './requests'

const rpcOptions: ConnectTransportOptions = {
  baseUrl: apiURL('/rpc').href,
  fetch: (input, options) => typeof input === 'string' && (input.endsWith('/DiscardTemporaryConversation') || input.endsWith('/CancelCodexLogin'))
    ? fetch(input, { ...options, keepalive: true })
    : fetch(input, options),
  interceptors: [next => async request => {
    const token = sessionToken()
    if (token && !request.header.has('Authorization')) request.header.set('Authorization', 'Bearer ' + token)
    return next(request)
  }],
}

export const rpcTransport = createConnectTransport(rpcOptions)
export const api = createClient(CloudService, rpcTransport)
export const {streamMessageSpeech: streamMessageSpeechRPC, recognizeSpeech: recognizeSpeechRPC} = createClient(CloudService,
  createConnectTransport({...rpcOptions, useBinaryFormat: true}))

export function acceptBrowserSession(token: string, signal?: AbortSignal) {
  return storeBrowserSession(token, async candidate => {
    const {account} = await api.getAccount({}, {signal, timeoutMs: 15000, headers: {Authorization: 'Bearer ' + candidate}})
    if (!account) throw new DisplayError(() => t('auth.loadFailed'))
    return account
  }, signal)
}
