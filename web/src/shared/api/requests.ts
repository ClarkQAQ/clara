import { downloadRequest } from './transfer-idle'
import { t } from '../i18n'
import { sessionToken } from '@clara/account/web/browser-session'
import { DisplayError } from '../errors/errors'
import { uploadRequest, type UploadInit, type UploadProgress } from './upload-request'

export function apiURL(path: string) {
  return new URL('/api' + path, location.origin)
}

function authorizedHeaders(initial?: HeadersInit) {
  const headers = new Headers(initial)
  const token = sessionToken()
  if (token) headers.set('Authorization', 'Bearer ' + token)
  return headers
}

export function authorizedRequest(url: URL, options: RequestInit) {
  const request = {...options, headers: authorizedHeaders(options.headers)}
  if (options.body instanceof Blob || options.body instanceof FormData) return uploadRequest(url, request)
  return fetch(url, request)
}

export function authorizedDownloadRequest(url: URL, options: RequestInit = {}) {
  return downloadRequest(url, {...options, headers: authorizedHeaders(options.headers)})
}

export async function authorizedUploadRequest(url: URL, options: UploadInit, onProgress?: UploadProgress): Promise<Response> {
  return uploadRequest(sameOriginURL(url.href), {...options, headers: authorizedHeaders(options.headers)}, onProgress)
}

export function sameOriginURL(value: string) {
  const url = new URL(value, location.origin)
  if (url.origin !== location.origin) throw new DisplayError(() => t('shared.invalidUrl'))
  return url
}
