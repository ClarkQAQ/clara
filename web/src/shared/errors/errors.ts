import { Code, ConnectError } from '@connectrpc/connect'
import { ErrorDetailSchema, type ErrorDetail } from '../../rpc/cloud/v1/errors_pb'
import { t } from '../i18n'
import { messages as errors } from '../i18n/catalog'

type ErrorTag = keyof typeof errors
type ReasonTag = Extract<ErrorTag, `error.reason.${string}`>
type StatusTag = ReasonTag | Extract<ErrorTag, `error.${'connect' | 'http'}.${string}`>

const connectMessages: Partial<Record<Code, StatusTag>> = {
  [Code.InvalidArgument]: 'error.connect.invalidArgument',
  [Code.DeadlineExceeded]: 'error.connect.timeout',
  [Code.NotFound]: 'error.reason.resource_not_found',
  [Code.AlreadyExists]: 'error.reason.resource_exists',
  [Code.PermissionDenied]: 'error.connect.permissionDenied',
  [Code.ResourceExhausted]: 'error.connect.resourceExhausted',
  [Code.FailedPrecondition]: 'error.connect.failedPrecondition',
  [Code.Aborted]: 'error.connect.aborted',
  [Code.OutOfRange]: 'error.connect.outOfRange',
  [Code.Unimplemented]: 'error.connect.unimplemented',
  [Code.Internal]: 'error.reason.internal',
  [Code.Unavailable]: 'error.connect.unavailable',
  [Code.DataLoss]: 'error.reason.internal',
  [Code.Unauthenticated]: 'error.reason.credentials_invalid',
}

const httpMessages: Partial<Record<number, StatusTag>> = {
  400: connectMessages[Code.InvalidArgument],
  401: connectMessages[Code.Unauthenticated],
  403: connectMessages[Code.PermissionDenied],
  404: connectMessages[Code.NotFound],
  405: connectMessages[Code.Unimplemented],
  408: connectMessages[Code.DeadlineExceeded],
  409: 'error.http.conflict',
  410: 'error.http.gone',
  412: 'error.reason.version_conflict',
  413: 'error.http.tooLarge',
  415: 'error.http.unsupportedFormat',
  428: 'error.http.reloadRequired',
  429: 'error.http.tooManyRequests',
  502: 'error.http.gateway',
  503: connectMessages[Code.Unavailable],
  504: connectMessages[Code.DeadlineExceeded],
  507: 'error.reason.storage_quota_exceeded',
}

function tagFor<K extends 'reason' | 'duration' | 'file'>(group: K, key: string) {
  const tag = `error.${group}.${key}` as const
  return Object.hasOwn(errors, tag) ? tag as Extract<ErrorTag, typeof tag> : undefined
}

// Older records contain translated text, sometimes without a reason code.
const legacyReasons = new Map<string, string>()
for (const [messages, reason] of [
  [errors['error.legacy.operationStarted'], 'operation_outcome_unknown'],
  [errors['error.legacy.operationUnknown'], 'operation_outcome_unknown'],
  [errors['error.legacy.operationConfirm'], 'operation_outcome_unknown'],
  [[
    '回复未通过 message_send 发出，请重试或检查模型是否支持工具调用。',
    'The reply wasn’t sent through message_send. Try again or check whether the model supports tool calls.',
    '回答未通过 message_send 发出。请重试或检查模型的工具调用支持。',
    'The answer wasn’t sent through message_send. Try again or check whether the model supports tool calls.',
  ], 'resident_reply_not_sent'],
  [errors['error.legacy.queueCleared'], 'delegation_queue_cleared'],
  [errors['error.legacy.queueCanceled'], 'delegation_queue_cancelled'],
] as const) {
  for (const message of messages) legacyReasons.set(message, reason)
}

const legacyTags = new Map<string, ReasonTag>()
for (const tag of Object.keys(errors).filter((key): key is ReasonTag => key.startsWith('error.reason.'))) {
  for (const message of errors[tag]) legacyTags.set(message, tag)
}

type Message = string | (() => string)

function displayText(message: Message) {
  return typeof message === 'function' ? message() : message
}

export class DisplayError extends Error {
  constructor(private readonly text: Message) {
    super()
  }

  override get message() {
    return displayText(this.text)
  }
}

class HttpResponseError extends Error {
  readonly status: number
  readonly reason: string

  constructor(response: Response, readonly fallback?: Message) {
    super(`HTTP ${response.status}`)
    this.status = response.status
    this.reason = response.headers.get('Clara-Error-Code') ?? ''
  }
}

export function checkHttpResponse(response: Response, fallback?: Message) {
  if (response.status === 413 && response.headers.get('Clara-Error-Code') === 'file_size_limit') {
    const tag = tagFor('file', response.headers.get('Clara-File-Kind') ?? '') ?? 'error.file.other'
    const limit = response.headers.get('Clara-File-Limit')
    const size = Number(limit)
    throw new DisplayError(() => {
      if (!limit || !Number.isFinite(size)) return t('error.reason.file_size_limit')
      const amount = size % 1048576 === 0 ? `${size / 1048576} MiB` : t('error.bytes', { count: size })
      return t(tag, { amount })
    })
  }
  if (!response.ok) throw new HttpResponseError(response, fallback)
  return response
}

function connectDetail(error: unknown) {
  return error instanceof ConnectError ? error.findDetails(ErrorDetailSchema).find(detail => detail.reason) : undefined
}

export function errorReason(error: unknown) {
  return error instanceof HttpResponseError ? error.reason : connectDetail(error)?.reason ?? ''
}

export function isCanceled(error: unknown) {
  return (error instanceof DOMException && error.name === 'AbortError') ||
    (error instanceof ConnectError && error.code === Code.Canceled)
}

export function isNetworkError(error: unknown) {
  return error instanceof TypeError && /fetch|network|load failed/i.test(error.message)
}

export function reasonMessage(reason: string, params?: Record<string, string>) {
  if (params?.limit && (reason === 'message_too_long' || reason === 'answer_too_long' || reason === 'search_too_long')) {
    const tag = reason === 'message_too_long' ? 'error.messageTooLong' : reason === 'answer_too_long' ? 'error.answerTooLong' : 'error.searchTooLong'
    return t(tag, { limit: t('error.bytes', { count: params.limit }) })
  }
  if (reason === 'device_reference_unavailable') {
    return params?.name ? t('error.device.namedUnavailable', { name: params.name }) : t('error.device.unavailable')
  }
  if (reason === 'duration_invalid' && params?.field) {
    const field = tagFor('duration', params.field)
    if (field) return t(field)
  }
  const tag = tagFor('reason', reason)
  if (!tag) return undefined
  const message = t(tag)
  if (reason === 'backup_model_channel_missing' || reason === 'backup_model_upstream_missing' ||
      reason === 'backup_model_key_missing' || reason === 'backup_model_channel_in_use') {
    return [message, params?.model_id, params?.channel_id, params?.upstream_model, params?.key_id].filter(Boolean).join(' · ')
  }
  return message
}

export function errorMessage(error: unknown): string {
  if (isCanceled(error)) return ''
  if (error instanceof DisplayError) return error.message || t('error.requestFailed')
  if (error instanceof ConnectError) {
    if (error.code === Code.Unknown && isNetworkError(error.cause)) return t('error.networkFailure')
    const detail = connectDetail(error)
    return reasonMessage(detail?.reason ?? '', detail?.params) ?? t(connectMessages[error.code] ?? 'error.requestFailed')
  }
  if (error instanceof HttpResponseError) {
    const message = reasonMessage(error.reason)
    if (message) return message
    const tag = httpMessages[error.status]
    if (tag) return t(tag)
    if (error.status >= 500) return t('error.reason.internal')
    return error.fallback ? displayText(error.fallback) : t('error.requestFailed')
  }
  return isNetworkError(error) ? t('error.networkFailure') : t('error.requestFailed')
}

export function isFormError(error: unknown) {
  if (error instanceof HttpResponseError) return error.status >= 400 && error.status < 500
  if (error instanceof ConnectError) {
    return [Code.InvalidArgument, Code.AlreadyExists, Code.FailedPrecondition, Code.OutOfRange].includes(error.code)
  }
  return error instanceof DisplayError
}

export function storedErrorMessage(detail: ErrorDetail | undefined, legacy: string, fallback: string, runID?: string) {
  if (!detail?.reason && !legacy) return ''
  const legacyCode = /(?:^|\n)(?:错误代码：|Error code: )([a-z_][a-z0-9_]*)(?: · HTTP (\d{3}))?(?:\n|$)/i.exec(legacy)
  const reason = detail?.reason || legacyCode?.[1] || legacyReasons.get(legacy) || ''
  const legacyTag = legacyTags.get(legacy)
  const message = reasonMessage(reason, detail?.params) ?? (legacyTag ? t(legacyTag) : fallback)
  if (!runID || !/^[a-z_][a-z0-9_]*$/.test(reason)) return message
  const status = detail?.upstreamHttpStatus || Number(legacyCode?.[2])
  const upstream = status >= 400 && status < 600 ? ` · HTTP ${status}` : ''
  return t('error.runDetails', { message, reason, upstream, runID })
}
