export const defaultAccountTimezone = 'Asia/Shanghai'

export function browserTimezone() {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || defaultAccountTimezone
}

export function supportsAccountTimezone(timezone: string) {
  try {
    new Intl.DateTimeFormat('zh-CN', { timeZone: timezone })
    return true
  } catch (error) {
    if (!(error instanceof RangeError)) throw error
    return false
  }
}

function timezoneLabel(timezone: string, at: Date) {
  try {
    const parts = new Intl.DateTimeFormat('en-US', { timeZone: timezone, timeZoneName: 'longOffset' }).formatToParts(at)
    const offset = parts.find(part => part.type === 'timeZoneName')?.value
    if (offset?.startsWith('GMT') || offset?.startsWith('UTC')) return `${timezone} (UTC${offset.slice(3) || '+00:00'})`
  } catch (error) {
    if (!(error instanceof RangeError)) throw error
  }
  return timezone
}

export function timezoneOptions(current: string, at = new Date()) {
  const zones = new Set(['UTC', defaultAccountTimezone, browserTimezone(), ...(Intl.supportedValuesOf?.('timeZone') ?? [])])
  if (current) zones.add(current)
  return [...zones].sort().map(value => ({ value, label: timezoneLabel(value, at) }))
}
