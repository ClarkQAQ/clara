import { t } from '../../../../web/src/shared/i18n'
import { useId, useState } from 'react'
import { SettingRow } from '../../../../web/src/shared/ui/forms/settings-components'
import {
  byteSizeInputValue, byteSizeUnits, durationInputValue, durationUnits, type SettingUnit,
} from './admin-settings-values'
import './admin-settings-inputs.css'

type SettingInputProps = {name: string; label: string}

export function IntegerSetting({name, label, value, positive, signed, unlimited}: {
  name: string; label: string; value: bigint; positive?: boolean; signed?: boolean; unlimited?: boolean
}) {
  const id = useId()
  return <SettingRow label={label} controlId={id} description={unlimited ? t('admin.unlimitedHint') : undefined} className="runtime-setting-field">
    <input id={id} name={name} type="number" inputMode={signed ? undefined : 'numeric'} step="1"
      min={signed ? undefined : positive ? 1 : 0} required defaultValue={String(value)} />
  </SettingRow>
}

export function DurationInput({name, label, value}: SettingInputProps & {value: string}) {
  return <MeasurementInput key={value} name={name} label={label} initial={durationInputValue(value)} units={durationUnits} />
}

export function ByteSizeInput({name, label, value, minimum, maximum}: SettingInputProps & {
  value: bigint
  minimum?: bigint
  maximum?: bigint
}) {
  return <MeasurementInput key={String(value)} name={name} label={label} initial={byteSizeInputValue(value)} units={byteSizeUnits}
    minimum={minimum} maximum={maximum} />
}

export function LimitMeasurement({name, label, duration, override, inherited, onMeasure}: SettingInputProps & {
  duration: boolean; override?: bigint; inherited: bigint; onMeasure?: (form: FormData) => void
}) {
  const value = override ?? inherited
  const initial = duration ? durationInputValue(`${value}ns`) : byteSizeInputValue(value)
  return <MeasurementInput name={name} label={label} units={duration ? durationUnits : byteSizeUnits}
    initial={override === undefined ? {...initial, amount: ''} : initial} minimum={1n} inherited={inherited} onMeasure={onMeasure} />
}

function MeasurementInput({name, label, initial, units, minimum = 0n, maximum, inherited, onMeasure}: SettingInputProps & {
  initial: {amount: string; unit: string}
  units: readonly SettingUnit[]
  minimum?: bigint
  maximum?: bigint
  inherited?: bigint
  onMeasure?: (form: FormData) => void
}) {
  const [unit, setUnit] = useState(units.find(option => option.value === initial.unit) ?? units[units.length - 1])
  const factor = Number(unit.factor)
  const placeholder = inherited === undefined ? undefined : inherited === 0n ? t('admin.unlimited') : String(Number(inherited) / factor)
  return <div className="setting-measurement" onChange={onMeasure && (event => {
    const form = event.currentTarget.closest('form')
    if (form) onMeasure(new FormData(form))
  })}>
    <input type="number" inputMode="decimal" name={name} aria-label={label} defaultValue={initial.amount}
      placeholder={placeholder} required={inherited === undefined} min={Number(minimum) / factor}
      max={maximum === undefined ? undefined : Number(maximum) / factor} step="any" />
    <select name={`${name}Unit`} aria-label={t('admin.unit.label', {label})} value={unit.value} onChange={event => {
      const next = units.find(option => option.value === event.currentTarget.value)
      if (next) setUnit(next)
    }}>
      {units.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select>
  </div>
}
