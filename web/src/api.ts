import { createClient } from '@connectrpc/connect'
import { createConnectTransport, type ConnectTransportOptions } from '@connectrpc/connect-web'
import { CloudService } from './rpc/clara/v1/cloud_pb'

export const tokenKey = 'clara-session'
const sessionToken = () => sessionStorage.getItem(tokenKey) ?? localStorage.getItem(tokenKey)

export function apiURL(path: string) {
  return new URL('/api' + path, location.origin)
}

const rpcOptions: ConnectTransportOptions = {
  baseUrl: apiURL('/rpc').href,
  fetch: (input, options) => typeof input === 'string' && input.endsWith('/DiscardTemporaryConversation')
    ? fetch(input, { ...options, keepalive: true })
    : fetch(input, options),
  interceptors: [next => async request => {
    const token = sessionToken()
    if (token) request.header.set('Authorization', 'Bearer ' + token)
    return next(request)
  }],
}

export const rpcTransport = createConnectTransport(rpcOptions)
export const api = createClient(CloudService, rpcTransport)
export const {streamMessageSpeech: streamMessageSpeechRPC} = createClient(CloudService,
  createConnectTransport({...rpcOptions, useBinaryFormat: true}))

export function authorizedRequest(url: URL, options: RequestInit) {
  const headers = new Headers(options.headers)
  const token = sessionToken()
  if (token) headers.set('Authorization', 'Bearer ' + token)
  return fetch(url, { ...options, headers })
}

export function fileRequest(path: string, options: RequestInit = {}) {
  if (isConversationFile(path)) {
    return prepareDownload({kind: 'conversation_file', path}, 'read', options.signal ?? undefined)
      .then(grant => fetch(sameOriginURL(grant.url), {...options, credentials: 'omit'}))
  }
  return workspaceFileRequest(path, options)
}

export function workspaceFileRequest(path: string, options: RequestInit = {}) {
  const url = apiURL('/files')
  url.searchParams.set('path', path)
  return authorizedRequest(url, options)
}

export function libraryRequest(resource: string, query?: URLSearchParams | Record<string, string>, options: RequestInit = {}) {
  const url = apiURL('/library/' + resource)
  url.search = new URLSearchParams(query).toString()
  return authorizedRequest(url, options)
}

export type TransferTarget = {
  kind: 'file' | 'conversation_upload' | 'conversation_file' | 'sticker' | 'instructions' | 'resident_instructions' | 'instructions_backup' | 'memory' | 'project_instructions' | 'index' | 'skills_zip' | 'shared'
  path?: string
  project?: string
  name?: string
  ids?: string[]
  entryId?: string
}

type UploadPlan = {
  mode: 'relay' | 'presigned'
  url: string
  method: string
  headers: Record<string, string>
  uploadId?: string
  expiresAt?: number
}

type UploadOptions = {
  overwrite?: boolean
  revision?: string
  signal?: AbortSignal
  onDirectUpload?: (id: string, expiresAt: number) => void
}

function transferRequest(path: string, body: unknown, signal?: AbortSignal) {
  return authorizedRequest(apiURL('/transfers/' + path), {
    method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body), signal,
  })
}

function sameOriginURL(value: string) {
  const url = new URL(value, location.origin)
  if (url.origin !== location.origin) throw new Error('传输地址无效')
  return url
}

export function completeResourceUpload(id: string, revision?: string, signal?: AbortSignal) {
  return transferRequest('uploads/' + encodeURIComponent(id) + '/complete', {revision}, signal)
}

export async function uploadResource(target: TransferTarget, body: Blob | string, options: UploadOptions = {}) {
  const {overwrite, revision, signal, onDirectUpload} = options
  const size = typeof body === 'string' ? new Blob([body]).size : body.size
  const response = await transferRequest('uploads', {target, size, overwrite, revision}, signal)
  if (!response.ok) return response
  const plan: UploadPlan = await response.json()
  if (plan.mode === 'relay') {
    return authorizedRequest(sameOriginURL(plan.url), {method: plan.method, headers: plan.headers, body, signal})
  }
  if (plan.mode !== 'presigned' || !plan.uploadId || !plan.expiresAt) throw new Error('上传凭据无效')
  const result = await fetch(plan.url, {
    method: plan.method, headers: plan.headers, body, signal, credentials: 'omit', redirect: 'error',
  })
  if (!result.ok) throw new Error('无法写入对象存储')
  onDirectUpload?.(plan.uploadId, plan.expiresAt)
  return completeResourceUpload(plan.uploadId, undefined, signal)
}

export async function discardConversationUpload(path: string) {
  const url = apiURL('/transfers/conversation-upload')
  url.searchParams.set('path', path)
  const response = await authorizedRequest(url, {method: 'DELETE', keepalive: true})
  if (!response.ok && response.status !== 403) throw new Error((await response.text()).trim() || '无法清除暂存文件')
}

type DownloadGrant = {
  url: string
  expiresAt: number
  revision: string
  contentType: string
  size: number
  backupAvailable?: boolean
}

async function prepareDownload(target: TransferTarget, purpose: 'download' | 'read' | 'preview', signal?: AbortSignal) {
  const response = await transferRequest('downloads', {target, purpose}, signal)
  if (!response.ok) throw new Error((await response.text()).trim() || '无法下载文件')
  return await response.json() as DownloadGrant
}

export async function prepareFilePreview(path: string, signal?: AbortSignal) {
  const grant = await prepareDownload({kind: isConversationFile(path) ? 'conversation_file' : 'file', path}, 'preview', signal)
  return {...grant, url: sameOriginURL(grant.url).href}
}

export type FilePreviewGrant = Awaited<ReturnType<typeof prepareFilePreview>>

export async function readResource(target: TransferTarget, signal?: AbortSignal) {
  const grant = await prepareDownload(target, 'read', signal)
  const response = await fetch(sameOriginURL(grant.url), {signal, credentials: 'omit'})
  if (!response.ok) throw new Error('无法读取文件')
  return {
    text: await response.text(),
    revision: grant.revision ? '"' + grant.revision + '"' : null,
    backupAvailable: grant.backupAvailable === true,
  }
}

export async function downloadResource(target: TransferTarget) {
  const grant = await prepareDownload(target, 'download')
  const link = document.createElement('a')
  link.href = sameOriginURL(grant.url).href
  link.download = target.name ?? ''
  link.click()
}

export async function download(path: string, name?: string) {
  await downloadResource({kind: isConversationFile(path) ? 'conversation_file' : 'file', path, name})
}

export function isConversationFile(path: string) {
  return path.startsWith('/mnt/conversation/')
}
