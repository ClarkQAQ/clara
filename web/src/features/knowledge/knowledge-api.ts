import { createClient } from '@connectrpc/connect'
import { apiURL, authorizedRequest, authorizedUploadRequest } from '../../shared/api/requests'
import { rpcTransport } from '../../shared/api/api'
import { type UploadProgress } from '../../shared/api/upload-request'
import { DisplayError, checkHttpResponse } from '../../shared/errors/errors'
import { libraryJSON, openLibraryFile, type LibraryNode } from '../library/library-nodes'
import { KnowledgeSpacesService, type KnowledgeAttachment } from '../../rpc/cloud/v1/knowledge_spaces_pb'

export const knowledgeApi = createClient(KnowledgeSpacesService, rpcTransport)

export type PageKey = {spaceId: string; pageId: string}
export type KnowledgeSelection = {spaceId: string; pageId: string; title: string; spaceName?: string; description?: string}

export function knowledgeAttachmentPath({spaceId, pageId}: PageKey, id?: string) {
  const path = '/knowledge/spaces/' + encodeURIComponent(spaceId) + '/pages/' + encodeURIComponent(pageId) + '/attachments'
  return id ? path + '/' + encodeURIComponent(id) : path
}

export function knowledgeAttachmentHref(page: PageKey, id: string) {
  return apiURL(knowledgeAttachmentPath(page, id)).pathname
}

const attachmentHref = /^\/api\/knowledge\/spaces\/(\w[\w.-]*)\/pages\/(\w[\w.-]*)\/attachments\/(\w[\w.-]*)$/

export function isKnowledgeAttachmentHref(href: string) {
  return attachmentHref.test(href)
}

export async function previewKnowledgeAttachment(href: string) {
  const match = attachmentHref.exec(href)
  if (!match) throw new DisplayError('附件地址无效')
  const [, spaceId, pageId, attachmentId] = match
  const node = await libraryJSON<Pick<LibraryNode, 'id'>>('entry', {spaceId, pageId, attachmentId})
  openLibraryFile(node.id)
}

export async function uploadKnowledgeAttachment(page: PageKey, file: File, {signal, onProgress, idempotencyKey}: {
  signal?: AbortSignal; onProgress?: UploadProgress; idempotencyKey?: string
} = {}) {
  const url = apiURL(knowledgeAttachmentPath(page))
  url.searchParams.set('name', file.name)
  const headers = new Headers({'Content-Type': file.type || 'application/octet-stream'})
  if (idempotencyKey) headers.set('Idempotency-Key', idempotencyKey)
  const request = {method: 'POST', body: file, headers, signal}
  const response = await (onProgress ? authorizedUploadRequest(url, request, onProgress) : authorizedRequest(url, request))
  checkHttpResponse(response, '无法上传附件')
  return await response.json() as KnowledgeAttachment
}

export async function readKnowledgeAttachment(href: string, signal?: AbortSignal, preview = false) {
  if (!isKnowledgeAttachmentHref(href)) throw new DisplayError('附件地址无效')
  const url = new URL(href, location.origin)
  if (preview) url.searchParams.set('preview','1')
  const response = await authorizedRequest(url, {signal})
  checkHttpResponse(response, '无法读取附件')
  return await response.blob()
}

export async function downloadKnowledgeAttachment(href: string, name: string) {
  const blob = await readKnowledgeAttachment(href)
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = name
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(url), 30_000)
}
