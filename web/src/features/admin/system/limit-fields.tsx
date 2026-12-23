import { t } from '../../../shared/i18n'
import { field } from '../../../shared/ui/forms/form-data'
import { SettingRow } from '../../../shared/ui/forms/settings-components'
import { useControlTooltip } from '../../../shared/ui/tooltip'
import { LimitMeasurement } from './admin-settings-inputs'
import { byteSizeSetting, durationSetting, settingInteger } from './admin-settings-values'

export type Limit = readonly [name: string, label: string, kind: 'int' | 'bytes' | 'time' | 'command' | 'file', description: string]

export function readLimit(form: FormData, [name, label, kind]: Limit) {
  const value = field(form, name)
  if (!value) return 0n
  if (kind === 'int') return settingInteger(value, label, 1n)
  if (kind === 'time' || kind === 'command') {
    const minimum = name === 'tick_retention' || name === 'temporary_ttl' ? 1_000_000n : 1n
    return BigInt(durationSetting(form, name, label, minimum).slice(0, -2))
  }
  return byteSizeSetting(form, name, label, 1n)
}

export function readLimits(form: FormData, items: readonly Limit[]) {
  const changes: Record<string, bigint> = {}
  for (const item of items) {
    if (form.has(item[0])) changes[item[0]] = readLimit(form, item)
  }
  return changes
}

export function LimitLabel({label, description}: {label: string; description: string}) {
  const tip = useControlTooltip({tooltip: description, side: 'above'})
  return <span className="runtime-limit-label" tabIndex={0} aria-describedby={tip.open ? tip.id : undefined}
    onPointerEnter={tip.enter} onPointerLeave={tip.leave}
    onFocus={event => tip.show(event.currentTarget)} onBlur={tip.hide}>{label}{tip.popover}</span>
}

export function LimitRow({item, inherited, override}: {item: Limit; inherited: bigint; override?: bigint}) {
  const [name, label, kind, description] = item
  const text = kind === 'file' ? t('admin.limits.fileHint', {description}) : description
  return <SettingRow label={<LimitLabel label={label} description={text} />} className="runtime-setting-field">
    {kind === 'int' ? <input type="number" name={name} aria-label={label} inputMode="numeric" min="1" step="1"
      defaultValue={override?.toString()} placeholder={inherited === 0n ? t('admin.unlimited') : String(inherited)} />
      : <LimitMeasurement name={name} label={label} duration={kind === 'time' || kind === 'command'}
        override={override} inherited={inherited} />}
  </SettingRow>
}
