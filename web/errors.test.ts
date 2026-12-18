import { expect, test } from 'bun:test'
import { create, toBinary } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { checkHttpResponse, DisplayError, errorMessage, errorReason, isFormError, storedErrorMessage } from './src/errors'
import { ErrorDetailSchema } from './src/rpc/cloud/v1/errors_pb'

function connectFailure(code: Code, reason: string, params: Record<string, string> = {}) {
  const detail = create(ErrorDetailSchema, {reason, params})
  return new ConnectError('private diagnostic', code, undefined, [
    {type: ErrorDetailSchema.typeName, value: toBinary(ErrorDetailSchema, detail)},
  ])
}

function httpFailure(status: number, reason = '') {
  const response = new Response('<html>private upstream diagnostic</html>', {
    status, headers: {'Clara-Error-Code': reason, 'Content-Type': 'text/html'},
  })
  try {
    checkHttpResponse(response)
  } catch (error) {
    expect(response.bodyUsed).toBe(false)
    return error
  }
  throw new Error('Expected an HTTP failure')
}

test('localizes Connect details before status and keeps identity verification machine-readable', () => {
  const error = connectFailure(Code.FailedPrecondition, 'security_verification_required')
  expect(errorReason(error)).toBe('security_verification_required')
  expect(errorMessage(error)).toBe('\u8BF7\u91CD\u65B0\u9A8C\u8BC1\u8EAB\u4EFD')
  expect(isFormError(error)).toBe(true)
  expect(errorReason(new ConnectError(errorMessage(error), Code.FailedPrecondition))).toBe('')

  const duration = connectFailure(Code.InvalidArgument, 'duration_invalid', {field: 'trash_retention'})
  expect(errorMessage(duration)).toBe('回收站保留时长须为带单位的正数')
  expect(errorMessage(connectFailure(Code.InvalidArgument, 'conversation_reference_unavailable')))
    .toBe('引用的聊天不可用，请移除引用或重新选择。')
  expect(errorMessage(connectFailure(Code.InvalidArgument, 'device_reference_unavailable')))
    .toBe('引用的设备不可用，请恢复连接或移除引用。')
  expect(errorMessage(connectFailure(Code.InvalidArgument, 'device_reference_unavailable', {name: '开发机'})))
    .toBe('设备「开发机」不可用，请恢复连接或移除引用。')
  expect(errorMessage(connectFailure(Code.InvalidArgument, 'desktop_name_invalid')))
    .toBe('设备名称须为 1 至 80 个字符')
})

test('falls back to Chinese status messages and hides unknown server and browser diagnostics', () => {
  const diagnostic = 'private diagnostic'
  expect(errorMessage(connectFailure(Code.PermissionDenied, 'future_reason'))).toBe(
    '\u6CA1\u6709\u6743\u9650\u6267\u884C\u6B64\u64CD\u4F5C',
  )
  expect(errorMessage(new Error(diagnostic))).not.toContain(diagnostic)
  expect(errorMessage(new DisplayError('Local UI message'))).toBe('Local UI message')
  expect(errorMessage(connectFailure(Code.Unauthenticated, 'credentials_invalid'))).toBe('登录信息无效')
  expect(errorMessage(httpFailure(401))).toBe('登录信息无效')
  expect(errorMessage(new DOMException('Canceled', 'AbortError'))).toBe('')
  expect(errorMessage(connectFailure(Code.Canceled, 'security_verification_required'))).toBe('')
})

test('localizes HTTP reasons without reading the body and uses the status for an HTML gateway error', () => {
  expect(errorMessage(httpFailure(409, 'resource_exists'))).toBe('\u540C\u540D\u8D44\u6E90\u5DF2\u5B58\u5728')
  expect(errorMessage(httpFailure(507, 'future_reason'))).toBe('\u8D26\u6237\u5BB9\u91CF\u4E0D\u8DB3')
  expect(errorMessage(httpFailure(502))).not.toContain('private upstream diagnostic')

  const response = Response.json({conflicts: ['example'], revision: 'v1'})
  expect(checkHttpResponse(response)).toBe(response)
  expect(response.bodyUsed).toBe(false)
})

test('localizes historical execution failures without displaying unrecognized diagnostic text', () => {
  const legacy = 'private diagnostic\n\u9519\u8BEF\u4EE3\u7801\uFF1Aupstream_timeout · HTTP 504\n\u8FD0\u884C ID\uFF1Aold'
  const detail = create(ErrorDetailSchema, {reason: 'upstream_timeout', upstreamHttpStatus: 504})
  const expected = '\u7B49\u5F85\u6A21\u578B\u4E0A\u6E38\u54CD\u5E94\u8D85\u65F6\u3002\n' +
    '\u9519\u8BEF\u4EE3\u7801\uFF1Aupstream_timeout · HTTP 504\n\u8FD0\u884C ID\uFF1Arun-1'
  expect(storedErrorMessage(undefined, legacy, 'Fallback', 'run-1')).toBe(expected)
  expect(storedErrorMessage(detail, 'private diagnostic', 'Fallback', 'run-1')).toBe(expected)
  expect(storedErrorMessage(undefined, 'private diagnostic', 'Fallback')).toBe('Fallback')
  expect(storedErrorMessage(undefined, '', 'Fallback')).toBe('')

  const stopped = '\u6301\u7EED\u76EE\u6807\u5DF2\u505C\u7528\u3002'
  expect(storedErrorMessage(undefined, stopped, 'Fallback')).toBe(stopped)
  expect(storedErrorMessage(create(ErrorDetailSchema, {reason:'goal_disabled'}), '', 'Fallback')).toBe(stopped)
})
