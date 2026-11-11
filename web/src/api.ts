import { createClient } from '@connectrpc/connect'
import { createConnectTransport } from '@connectrpc/connect-web'
import { CloudService } from './rpc/clara/v1/cloud_pb'

export const tokenKey = 'clara-session'
export const api = createClient(CloudService, createConnectTransport({
  baseUrl: new URL('/rpc', location.origin).href,
  fetch: (input, options) => typeof input === 'string' && input.endsWith('/DiscardTemporaryConversation')
    ? fetch(input, { ...options, keepalive: true })
    : fetch(input, options),
  interceptors: [next => async request => {
    const token = (sessionStorage.getItem(tokenKey) ?? localStorage.getItem(tokenKey))
    if (token) request.header.set('Authorization', 'Bearer ' + token)
    return next(request)
  }],
}))

export function fileRequest(path: string, options: RequestInit = {}) {
  const url = new URL('/files', location.origin)
  url.searchParams.set('path', path)
  const headers = new Headers(options.headers)
  headers.set('Authorization', 'Bearer ' + (sessionStorage.getItem(tokenKey) ?? localStorage.getItem(tokenKey)))
  return fetch(url, { ...options, headers })
}

export async function download(path: string, name?: string) {
  const result = await fileRequest(path)
  if (!result.ok) throw new Error('无法下载文件')
  const url = URL.createObjectURL(await result.blob())
  const link = document.createElement('a')
  link.href = url
  link.download = name ?? path.split('/').at(-1) ?? 'download'
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1500)
}
