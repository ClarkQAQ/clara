import { t } from '../i18n'
import { DisplayError, checkHttpResponse } from '../errors/errors'
import { type UploadProgress } from './upload-request'
import { sameOriginURL, apiURL, authorizedRequest, authorizedUploadRequest } from './requests'
import { getLimits } from './limits'
import { api } from './api'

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
  kind: 'library' | 'file' | 'conversation_upload' | 'conversation_file' | 'instructions' | 'resident_instructions' | 'memory' | 'project_instructions' | 'shared'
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

export function completeResourceUpload(id: string, revision?: string, signal?: AbortSignal) {
  return transferRequest('uploads/' + encodeURIComponent(id) + '/complete', {revision}, signal)
}

export async function uploadResource(target: TransferTarget, body: Blob | string, options: UploadOptions = {}) {
  const {overwrite, revision, signal, onProgress, onDirectUpload} = options
  const size = typeof body === 'string' ? new Blob([body]).size : body.size
  onProgress?.(undefined)
  const kindHint = typeof body === 'string' ? 'text' :
    size > getLimits().pdf_bytes && await body.slice(0, 5).text() === '%PDF-' ? 'pdf' : undefined
  const response = await transferRequest('uploads', {target, size, overwrite, revision, kindHint}, signal)
  if (!response.ok) return response
  const plan: UploadPlan = await response.json()
  if (plan.mode === 'relay') {
    const url = sameOriginURL(plan.url)
    const request = {method: plan.method, headers: plan.headers, body, signal}
    return onProgress ? authorizedUploadRequest(url, request, onProgress) : authorizedRequest(url, request)
  }
  if (plan.mode !== 'presigned' || !plan.uploadId || !plan.expiresAt) throw new DisplayError(() => t('shared.invalidUpload'))
  const result = await fetch(plan.url, {
    method: plan.method, headers: plan.headers, body, signal, credentials: 'omit', redirect: 'error',
  })
  if (!result.ok) throw new DisplayError(() => t('shared.storageWrite'))
  onProgress?.('processing')
  onDirectUpload?.(plan.uploadId, plan.expiresAt)
  return completeResourceUpload(plan.uploadId, undefined, signal)
}

export async function uploadChatFile(file: File, signal?: AbortSignal) {
  const path = '/files/' + crypto.randomUUID() + '/' + file.name
  const response = await uploadResource({kind: 'conversation_upload', path}, file, {signal})
  checkHttpResponse(response, () => t('shared.uploadError'))
  return await response.json() as {id: string; path: string; name: string}
}

export async function discardConversationUpload(path: string) {
  const url = apiURL('/transfers/conversation-upload')
  url.searchParams.set('path', path)
  const response = await authorizedRequest(url, {method: 'DELETE', keepalive: true})
  if (response.status !== 403) checkHttpResponse(response, () => t('shared.cleanup'))
}

export type ImagePreview = {
  blurhash?: string
  imageWidth?: number
  imageHeight?: number
}

type DownloadGrant = ImagePreview & {
  url: string
  expiresAt: number
  revision: string
  contentType: string
  size: number
  defaultText?: string
}

export async function prepareDownload(target: TransferTarget, purpose: 'download' | 'read' | 'preview', signal?: AbortSignal) {
  const response = await transferRequest('downloads', {target, purpose}, signal)
  checkHttpResponse(response, () => t('shared.downloadError'))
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
  checkHttpResponse(response, () => t('documents.readError'))
  return {
    text: await response.text(),
    defaultText: grant.defaultText,
    revision: grant.revision ? '"' + grant.revision + '"' : null,
  }
}

export async function downloadResource(target: TransferTarget, signal?: AbortSignal) {
  const grant = await prepareDownload(target, 'download', signal)
  if (!signal?.aborted) downloadURL(grant.url, target.name)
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
  return path.startsWith('/files/')
}
