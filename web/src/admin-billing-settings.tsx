import { useId, useState } from 'react'
import { DurationInput } from './admin-settings-inputs'
import { billingAmountPattern, unlimitedSubscriptionDuration } from './admin-settings-values'
import { Switch } from './form-controls'
import { PlusIcon, TrashIcon } from './openai-icons'
import { SettingRow } from './settings-components'
import type { RuntimeBillingSettings } from './rpc/cloud/v1/runtime_settings_pb'

type TierDraft = Omit<RuntimeBillingSettings['tiers'][number], '$typeName' | '$unknown' | 'windows'> & {
  noExpiration: boolean
  windows: Omit<RuntimeBillingSettings['tiers'][number]['windows'][number], '$typeName' | '$unknown'>[]
}

const initialDuration = '720h'

export function BillingSettingsFields({settings, edited}: {
  settings: Pick<RuntimeBillingSettings, 'currency' | 'tiers' | 'defaultTierId'>
  edited: () => void
}) {
  const defaultTierControl = useId()
  const [defaultTierId, setDefaultTierId] = useState(settings.defaultTierId)
  const [tiers, setTiers] = useState<TierDraft[]>(() => settings.tiers.map(tier => {
    const noExpiration = tier.defaultDuration === unlimitedSubscriptionDuration
    return {...tier, noExpiration, defaultDuration: noExpiration ? initialDuration : tier.defaultDuration}
  }))
  function updateTier(id: string, next: Partial<TierDraft>) {
    setTiers(current => current.map(tier => tier.id === id ? {...tier, ...next} : tier))
    edited()
  }
  function addTier() {
    const tier = {id: crypto.randomUUID(), name: '', defaultDuration: initialDuration, noExpiration: false, unlimited: false, windows: []}
    setTiers(current => [...current, tier])
    edited()
  }
  function removeTier(id: string) {
    setTiers(current => current.filter(tier => tier.id !== id))
    setDefaultTierId(current => current === id ? '' : current)
    edited()
  }
  function addWindow(tier: TierDraft) {
    const window = {id: crypto.randomUUID(), name: '', period: '168h', amount: ''}
    updateTier(tier.id, {windows: [...tier.windows, window]})
  }

  return <div className="billing-tiers">
    <SettingRow label="计价币种">{settings.currency || '—'}</SettingRow>
    <SettingRow label="新账号默认档位" controlId={defaultTierControl} className="runtime-setting-field">
      <select id={defaultTierControl} name="defaultTierId" value={defaultTierId}
        onChange={event => setDefaultTierId(event.currentTarget.value)}>
        <option value="">不分配</option>
        {tiers.map((tier, index) => <option key={tier.id} value={tier.id}>{tier.name.trim() || `档位 ${index + 1}`}</option>)}
      </select>
    </SettingRow>
    {tiers.map((tier, index) => {
      const tierField = `tier:${tier.id}`
      return <fieldset key={tier.id} className="billing-tier" aria-label={tier.name || `订阅档位 ${index + 1}`}>
        <input type="hidden" name="billingTier" value={tier.id} />
        <div className="billing-tier-summary">
          <label>档位名称<input name={`${tierField}:name`} value={tier.name} required
            onChange={event => updateTier(tier.id, {name: event.target.value})} /></label>
          <div className="billing-input-group">
            <div className="billing-duration-heading">
              <span>订阅时长</span>
              <Switch label="永不过期" name={`${tierField}:noExpiration`} checked={tier.noExpiration}
                onChange={event => updateTier(tier.id, {noExpiration: event.currentTarget.checked})} />
            </div>
            <fieldset className="billing-tier-duration" hidden={tier.noExpiration} disabled={tier.noExpiration}>
              <DurationInput name={`${tierField}:duration`} label="订阅时长" value={tier.defaultDuration} />
            </fieldset>
          </div>
          <button type="button" className="icon danger" aria-label={`移除档位 ${tier.name || index + 1}`}
            onClick={() => removeTier(tier.id)}><TrashIcon /></button>
        </div>
        <Switch label="不限额度" name={`${tierField}:unlimited`} checked={tier.unlimited}
          onChange={event => updateTier(tier.id, {unlimited: event.currentTarget.checked})} />
        <fieldset className="billing-windows" hidden={tier.unlimited} disabled={tier.unlimited}>
          {tier.windows.map((window, index) => {
            const windowField = `${tierField}:window:${window.id}`
            return <div className="billing-window" key={window.id} role="group" aria-label={window.name || `额度 ${index + 1}`}>
              <input type="hidden" name={`${tierField}:window`} value={window.id} />
              <label>额度名称<input name={`${windowField}:name`} defaultValue={window.name} required /></label>
              <div className="billing-input-group">
                <span>重置周期</span>
                <DurationInput name={`${windowField}:period`} label="重置周期" value={window.period} />
              </div>
              <label>周期额度<input name={`${windowField}:amount`} inputMode="decimal" pattern={billingAmountPattern}
                defaultValue={window.amount} required /></label>
              <button type="button" className="icon danger" aria-label={`移除额度 ${window.name || index + 1}`}
                onClick={() => updateTier(tier.id, {windows: tier.windows.filter(item => item.id !== window.id)})}><TrashIcon /></button>
            </div>
          })}
          <div><button type="button" className="chip" onClick={() => addWindow(tier)}><PlusIcon />添加额度</button></div>
        </fieldset>
      </fieldset>
    })}
    <div className="billing-add-tier">
      <button type="button" className="chip" onClick={addTier}><PlusIcon />添加档位</button>
    </div>
  </div>
}
