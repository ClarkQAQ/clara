import { createClient } from '@connectrpc/connect'
import { createConnectTransport, type ConnectTransportOptions } from '@connectrpc/connect-web'
import { sessionToken } from '@clara/account/web/browser-session'
import { CloudService } from '../../rpc/cloud/v1/cloud_pb'
import { applyWebTimeouts } from './timeouts'
import { apiURL } from './requests'

const rpcOptions: ConnectTransportOptions = {
  baseUrl: apiURL('/rpc').href,
  fetch: (input, options) => typeof input === 'string' && (input.endsWith('/DiscardTemporaryConversation') || input.endsWith('/CancelCodexLogin') ||
      input.endsWith('/ContainerAction') && new Headers(options?.headers).has('Clara-Detach'))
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

let bootstrap: Promise<void> | undefined

export function loadWebTimeouts() {
  return bootstrap ??= api.getClientLimits({webTimeoutsOnly: true})
    .then(({limits}) => applyWebTimeouts(limits))
    .catch(() => {})
    .finally(() => { bootstrap = undefined })
}
