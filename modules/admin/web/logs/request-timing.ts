import type { RequestLog } from '../../../../web/src/rpc/cloud/v1/observability_pb'

export type RequestAttempt = {
  channel?: string
  channel_name?: string
  model?: string
  key_name?: string
  protocol?: string
  status?: number
  result: string
  duration_ms?: number
  first_output_at?: number
  output_ms?: number
  errors?: {at: number; duration_ms: number; status?: number; code: string; message?: string}[]
}

type RequestTimes = Pick<RequestLog, 'startedAt' | 'finishedAt' | 'retryStartedAt' | 'priorFailedMs'>

export function requestDuration(entry: RequestTimes, now: number) {
  const start = Number(entry.retryStartedAt || entry.startedAt)
  const elapsed = Math.max(0, (Number(entry.finishedAt) || now) - Number(entry.startedAt))
  return {start, elapsed, total: Number(entry.startedAt) - start + elapsed}
}

export function requestTimings(entry: RequestTimes, attempts: RequestAttempt[], now: number) {
  const {start, elapsed, total} = requestDuration(entry, now)
  const output = attempts.find(attempt => attempt.first_output_at !== undefined)
  const priorFailed = Number(entry.priorFailedMs)
  let failed: number | undefined = priorFailed
  let upstream: number | undefined
  for (const attempt of attempts) {
    if (!attempt.channel) continue
    if (attempt.result === 'failed' || attempt.result === 'unavailable') {
      if (attempt.duration_ms === undefined) failed = undefined
      else if (failed !== undefined) failed += attempt.duration_ms
    } else if (attempt.result === 'succeeded') {
      // Error offsets share the candidate start, including compact fallback.
      const fallback = attempt.errors?.reduce((last, error) => Math.max(last, error.duration_ms), 0) ?? 0
      if (failed !== undefined) failed += fallback
      if (attempt.duration_ms !== undefined) upstream = Math.max(0, attempt.duration_ms - fallback)
    }
  }
  return {
    total, elapsed, upstream, failed,
    retryWait: Math.max(0, Number(entry.startedAt) - start - priorFailed),
    firstOutput: output?.first_output_at === undefined ? undefined : Math.max(0, output.first_output_at - start),
    output: output?.output_ms,
  }
}
