import { t } from '../../../../web/src/shared/i18n'
import { DisplayError } from '../../../../web/src/shared/errors/errors'

const maxInt64 = 9223372036854775807n
const second = 1_000_000_000n
const millisecond = 1_000_000n

export const billingAmountPattern = '(0|[1-9][0-9]{0,63})([.][0-9]{1,14})?'

export type SettingUnit = {value: string; label: string; factor: bigint}

export const durationUnits: readonly SettingUnit[] = [
  {value: 'd', get label() { return t('admin.unit.days') }, factor: 86_400n * second},
  {value: 'h', get label() { return t('admin.unit.hoursShort') }, factor: 3_600n * second},
  {value: 'm', get label() { return t('admin.unit.minutes') }, factor: 60n * second},
  {value: 's', get label() { return t('admin.unit.seconds') }, factor: second},
  {value: 'ms', label: 'ms', factor: 1_000_000n},
  {value: 'us', label: 'µs', factor: 1_000n},
  {value: 'ns', label: 'ns', factor: 1n},
]

export const byteSizeUnits: readonly SettingUnit[] = [
  {value: 'B', label: 'B', factor: 1n},
  {value: 'K', label: 'KiB', factor: 1n << 10n},
  {value: 'M', label: 'MiB', factor: 1n << 20n},
  {value: 'G', label: 'GiB', factor: 1n << 30n},
  {value: 'T', label: 'TiB', factor: 1n << 40n},
]
const byteSizeDisplayUnits = [...byteSizeUnits].reverse()

export function durationInputValue(value: string) {
  const nanoseconds = durationNanoseconds(value)
  return nanoseconds === undefined ? {amount: '', unit: 'ns'} : inputValue(nanoseconds, durationUnits, 'ns')
}

export function byteSizeInputValue(value: bigint) {
  return inputValue(value, byteSizeDisplayUnits, 'B')
}

function inputValue(value: bigint, units: readonly SettingUnit[], baseUnit: string) {
  const scaled = value * 1000n
  for (const unit of units) {
    if (value >= unit.factor && scaled % unit.factor === 0n) {
      const thousandths = scaled / unit.factor
      const whole = String(thousandths / 1000n)
      const fraction = String(thousandths % 1000n).padStart(3, '0').replace(/0+$/, '')
      return {amount: fraction ? `${whole}.${fraction}` : whole, unit: unit.value}
    }
  }
  return {amount: String(value), unit: baseUnit}
}

export function durationSetting(form: FormData, name: string, label: string, minimum = 1n) {
  return `${readQuantity(form, name, label, durationUnits, t('admin.unit.nanoseconds'), minimum, maxInt64)}ns`
}

export function millisecondSetting(form: FormData, name: string, label: string, maximum = maxInt64) {
  const nanoseconds = readQuantity(form, name, label, durationUnits, t('admin.unit.nanoseconds'), millisecond, maximum)
  if (nanoseconds % millisecond !== 0n) throw new DisplayError(() => t('admin.validation.milliseconds', {label}))
  return `${nanoseconds}ns`
}

export function byteSizeSetting(form: FormData, name: string, label: string, minimum = 0n, maximum = maxInt64) {
  return readQuantity(form, name, label, byteSizeUnits, t('admin.unit.bytes'), minimum, maximum)
}

function readQuantity(form: FormData, name: string, label: string, units: readonly SettingUnit[], baseLabel: string, minimum: bigint, maximum: bigint) {
  const rawUnit = form.get(`${name}Unit`)
  const unit = units.find(candidate => candidate.value === rawUnit)
  if (!unit) throw new DisplayError(() => t('admin.validation.unit', {label}))

  const rawAmount = form.get(name)
  if (typeof rawAmount !== 'string' || !/^(?:\d+(?:\.\d+)?|\.\d+)$/.test(rawAmount)) {
    throw new DisplayError(() => t('admin.validation.nonnegative', {label}))
  }

  const [whole, decimals = ''] = rawAmount.split('.')
  const fraction = decimals.replace(/0+$/, '')
  const divisor = 10n ** BigInt(fraction.length)
  const scaledFraction = BigInt(fraction || '0') * unit.factor
  if (scaledFraction % divisor !== 0n) throw new DisplayError(() => t('admin.validation.whole', {label, baseLabel}))

  const value = BigInt(whole || '0') * unit.factor + scaledFraction / divisor
  if (value < minimum || value > maximum) throw new DisplayError(() => t('admin.validation.range', {label}))
  return value
}

export function settingInteger(value: string, label: string, minimum: bigint, maximum = maxInt64) {
  if (!/^-?[0-9]+$/.test(value)) throw new DisplayError(() => t('admin.validation.integer', {label}))
  const number = BigInt(value)
  if (number < minimum || number > maximum) throw new DisplayError(() => t('admin.validation.range', {label}))
  return number
}

export function durationNanoseconds(value: string) {
  let remaining = value.startsWith('+') ? value.slice(1) : value
  let total = 0n
  while (remaining) {
    const part = /^(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|μs|ms|s|m|h)/u.exec(remaining)
    if (!part) return undefined
    const [whole, fraction = ''] = part[1].split('.')
    const unit = durationUnits.find(candidate => candidate.value === part[2].replace(/[µμ]/u, 'u'))
    if (!unit) return undefined
    total += BigInt(whole || '0') * unit.factor
    if (fraction) total += BigInt(fraction) * unit.factor / (10n ** BigInt(fraction.length))
    if (total > maxInt64) return undefined
    remaining = remaining.slice(part[0].length)
  }
  return total > 0n ? total : undefined
}
