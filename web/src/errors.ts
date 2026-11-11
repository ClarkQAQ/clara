import { Code, ConnectError } from '@connectrpc/connect'

export function isCanceled(reason: unknown) {
  return (reason instanceof DOMException && reason.name === 'AbortError') ||
    (reason instanceof ConnectError && reason.code === Code.Canceled)
}

export function errorMessage(reason: unknown): string {
  if (isCanceled(reason)) return ''
  if (reason instanceof ConnectError) {
    switch (reason.code) {
      case Code.Unauthenticated:
        return '登录信息无效或已过期'
      case Code.DeadlineExceeded:
        return '请求超时，请重试'
      case Code.Unavailable:
        return '暂时无法连接服务，请检查网络后重试'
      case Code.Internal:
      case Code.DataLoss:
        return '服务暂时异常，请稍后重试'
      case Code.Unknown:
        return errorMessage(reason.cause ?? new Error('请求失败，请重试'))
      default:
        return reason.rawMessage || '请求失败，请重试'
    }
  }
  if (reason instanceof TypeError && /fetch|network|load failed/i.test(reason.message)) {
    return '网络连接失败，请检查网络后重试'
  }
  return reason instanceof Error ? reason.message : '请求失败，请重试'
}

export function isFormError(reason: unknown) {
  if (!(reason instanceof ConnectError)) {
    return reason instanceof Error && !(reason instanceof TypeError) && !isCanceled(reason)
  }
  return [Code.InvalidArgument, Code.AlreadyExists, Code.FailedPrecondition, Code.OutOfRange].includes(reason.code)
}
