import { createClient } from '@connectrpc/connect'
import { createConnectTransport } from '@connectrpc/connect-web'
import { CloudService } from './rpc/clara/v1/cloud_pb'

export const tokenKey = 'clara-session'
const sessionToken = () => sessionStorage.getItem(tokenKey) ?? localStorage.getItem(tokenKey)
export const api = createClient(CloudService, createConnectTransport({
  baseUrl: new URL('/rpc', location.origin).href,
  fetch: (input, options) => typeof input === 'string' && input.endsWith('/DiscardTemporaryConversation')
    ? fetch(input, { ...options, keepalive: true })
    : fetch(input, options),
  interceptors: [next => async request => {
    const token = sessionToken()
    if (token) request.header.set('Authorization', 'Bearer ' + token)
    return next(request)
  }],
}))

function authorizedRequest(url: URL, options: RequestInit) {
  const headers = new Headers(options.headers)
  const token = sessionToken()
  if (token) headers.set('Authorization', 'Bearer ' + token)
  return fetch(url, { ...options, headers })
}

export function fileRequest(path: string, options: RequestInit = {}) {
  const url = new URL('/files', location.origin)
  url.searchParams.set('path', path)
  return authorizedRequest(url, options)
}

export function libraryRequest(resource: string, query?: URLSearchParams | Record<string, string>, options: RequestInit = {}) {
  const url = new URL('/library/' + resource, location.origin)
  url.search = new URLSearchParams(query).toString()
  return authorizedRequest(url, options)
}

export async function download(path: string, name?: string) {
  const result = await fileRequest(path)
  if (!result.ok) throw new Error('无法下载文件')
  await downloadResponse(result, name ?? path.split('/').at(-1) ?? 'download')
}

export async function downloadResponse(result: Response, name: string) {
  const url = URL.createObjectURL(await result.blob())
  const link = document.createElement('a')
  link.href = url
  link.download = name
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1500)
}
