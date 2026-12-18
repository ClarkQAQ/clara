import { createClient } from '@connectrpc/connect'
import { createConnectTransport, type ConnectTransportOptions } from '@connectrpc/connect-web'
import { sessionToken, storeBrowserSession } from './browser-session'
import { DisplayError, checkHttpResponse } from './errors'
import { CloudService } from './rpc/cloud/v1/cloud_pb'
import { uploadRequest, type UploadProgress } from './upload-request'

export type { UploadProgress } from './upload-request'
export { tokenKey } from './browser-session'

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
    if (!account) throw new DisplayError('无法读取账号，请重试')
    return account
  }, signal)
}

function authorizedHeaders(initial?: HeadersInit) {
  const headers = new Headers(initial)
  const token = sessionToken()
  if (token) headers.set('Authorization', 'Bearer ' + token)
  return headers
}

export function authorizedRequest(url: URL, options: RequestInit) {
  return fetch(url, {...options, headers: authorizedHeaders(options.headers)})
}

export async function authorizedUploadRequest(url: URL, options: RequestInit, onProgress: UploadProgress): Promise<Response> {
  return uploadRequest(sameOriginURL(url.href), {...options, headers: authorizedHeaders(options.headers)}, onProgress)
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
  kind: 'library' | 'file' | 'conversation_upload' | 'conversation_file' | 'instructions' | 'resident_instructions' | 'instructions_backup' | 'memory' | 'project_instructions' | 'index' | 'shared' | 'pack_zip' | 'pack_sticker'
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
  onProgress?: UploadProgress
  onDirectUpload?: (id: string, expiresAt: number) => void
}

function transferRequest(path: string, body: unknown, signal?: AbortSignal) {
  return authorizedRequest(apiURL('/transfers/' + path), {
    method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body), signal,
  })
}

function sameOriginURL(value: string) {
  const url = new URL(value, location.origin)
  if (url.origin !== location.origin) throw new DisplayError('传输地址无效')
  return url
}

export function completeResourceUpload(id: string, revision?: string, signal?: AbortSignal) {
  return transferRequest('uploads/' + encodeURIComponent(id) + '/complete', {revision}, signal)
}

export async function uploadResource(target: TransferTarget, body: Blob | string, options: UploadOptions = {}) {
  const {overwrite, revision, signal, onProgress, onDirectUpload} = options
  const size = typeof body === 'string' ? new Blob([body]).size : body.size
  onProgress?.(undefined)
  const response = await transferRequest('uploads', {target, size, overwrite, revision}, signal)
  if (!response.ok) return response
  const plan: UploadPlan = await response.json()
  if (plan.mode === 'relay') {
    const url = sameOriginURL(plan.url)
    const request = {method: plan.method, headers: plan.headers, body, signal}
    return onProgress ? authorizedUploadRequest(url, request, onProgress) : authorizedRequest(url, request)
  }
  if (plan.mode !== 'presigned' || !plan.uploadId || !plan.expiresAt) throw new DisplayError('上传凭据无效')
  const result = await fetch(plan.url, {
    method: plan.method, headers: plan.headers, body, signal, credentials: 'omit', redirect: 'error',
  })
  if (!result.ok) throw new DisplayError('无法写入对象存储')
  onProgress?.('processing')
  onDirectUpload?.(plan.uploadId, plan.expiresAt)
  return completeResourceUpload(plan.uploadId, undefined, signal)
}

export async function uploadChatFile(file: File, signal?: AbortSignal) {
  const path = '/mnt/files/' + crypto.randomUUID() + '/' + file.name
  const response = await uploadResource({kind: 'conversation_upload', path}, file, {signal})
  checkHttpResponse(response, '无法上传文件')
  return await response.json() as {id: string; path: string; name: string}
}

export async function discardConversationUpload(path: string) {
  const url = apiURL('/transfers/conversation-upload')
  url.searchParams.set('path', path)
  const response = await authorizedRequest(url, {method: 'DELETE', keepalive: true})
  if (response.status !== 403) checkHttpResponse(response, '无法清除暂存文件')
}

type DownloadGrant = {
  url: string
  expiresAt: number
  revision: string
  contentType: string
  size: number
  backupAvailable?: boolean
}

export async function prepareDownload(target: TransferTarget, purpose: 'download' | 'read' | 'preview', signal?: AbortSignal) {
  const response = await transferRequest('downloads', {target, purpose}, signal)
  checkHttpResponse(response, '无法下载文件')
  return await response.json() as DownloadGrant
}

export async function prepareFilePreview(path: string, signal?: AbortSignal) {
  const grant = await prepareDownload({kind: isConversationFile(path) ? 'conversation_file' : 'file', path}, 'preview', signal)
  return {...grant, url: sameOriginURL(grant.url).href}
}

export type FilePreviewGrant = Awaited<ReturnType<typeof prepareFilePreview>>

export async function prepareAdminBlob(digest: string, preview: boolean, signal?: AbortSignal) {
  const grant = await api.adminCreateBlobDownload({digest, preview}, {signal})
  return {name: grant.name, contentType: grant.contentType, revision: digest,
    size: Number(grant.size), expiresAt: Number(grant.expiresAt), url: sameOriginURL(grant.url).href}
}

export async function readResource(target: TransferTarget, signal?: AbortSignal) {
  const grant = await prepareDownload(target, 'read', signal)
  const response = await fetch(sameOriginURL(grant.url), {signal, credentials: 'omit'})
  checkHttpResponse(response, '无法读取文件')
  return {
    text: await response.text(),
    revision: grant.revision ? '"' + grant.revision + '"' : null,
    backupAvailable: grant.backupAvailable === true,
  }
}

export async function downloadResource(target: TransferTarget) {
  const grant = await prepareDownload(target, 'download')
  downloadURL(grant.url, target.name)
}

export function downloadURL(url: string, name = '') {
  const link = document.createElement('a')
  link.href = sameOriginURL(url).href
  link.download = name
  link.click()
}

export async function download(path: string, name?: string) {
  await downloadResource({kind: isConversationFile(path) ? 'conversation_file' : 'file', path, name})
}

export function isConversationFile(path: string) {
  return path.startsWith('/mnt/files/')
}
