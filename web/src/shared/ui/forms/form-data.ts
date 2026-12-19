import { parseAccountLocalTime } from '../../lib/account-time'

export function field(data:FormData,name:string) {return String(data.get(name) ?? '').trim()}

export function timeValue(data:FormData,name:string,timezone:string,original?:bigint) {
  const value=field(data,name)
  return value ? parseAccountLocalTime(value, timezone, original || undefined) : 0n
}
