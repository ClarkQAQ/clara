import { useId, useState } from 'react'
import { SettingRow } from './settings-components'
import { Switch } from './form-controls'
import {
  byteSizeInputValue, byteSizeUnits, durationInputValue, durationUnits, unlimitedSubscriptionDuration, type SettingUnit,
} from './admin-settings-values'
import './admin-settings-inputs.css'

type SettingInputProps = {name: string; label: string}

export function IntegerSetting({name, label, value, positive, signed, unlimited}: {
  name: string; label: string; value: bigint; positive?: boolean; signed?: boolean; unlimited?: boolean
}) {
  const id = useId()
  return <SettingRow label={label} controlId={id} description={unlimited ? '不限填 0' : undefined} className="runtime-setting-field">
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

function MeasurementInput({name, label, initial, units, minimum = 0n, maximum}: SettingInputProps & {
  initial: {amount: string; unit: string}
  units: readonly SettingUnit[]
  minimum?: bigint
  maximum?: bigint
}) {
  const [unit, setUnit] = useState(units.find(option => option.value === initial.unit) ?? units[units.length - 1])
  const factor = Number(unit.factor)
  return <div className="setting-measurement">
    <input type="number" inputMode="decimal" name={name} aria-label={label} defaultValue={initial.amount}
      min={Number(minimum) / factor} max={maximum === undefined ? undefined : Number(maximum) / factor} step="any" required />
    <select name={`${name}Unit`} aria-label={`${label}单位`} value={unit.value} onChange={event => {
      const next = units.find(option => option.value === event.currentTarget.value)
      if (next) setUnit(next)
    }}>
      {units.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select>
  </div>
}

export function SubscriptionDuration({name, label, value}: SettingInputProps & {value: string}) {
  const [permanent, setPermanent] = useState(value === unlimitedSubscriptionDuration)
  return <div className="billing-duration">
    <div className="billing-duration-label"><span>{label}</span>
      <Switch name={name + 'Permanent'} label="永久" aria-label={label + '永久'} checked={permanent}
        onChange={event => setPermanent(event.target.checked)} />
    </div>
    {!permanent && <DurationInput name={name} label={label} value={value === unlimitedSubscriptionDuration ? '720h' : value} />}
  </div>
}
