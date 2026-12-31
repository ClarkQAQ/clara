import { quota } from '@clara/containers/web/model'
import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import type { BillingCatalog, RedemptionCode } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { api } from '../../../../web/src/shared/api/api'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { DateTimePicker } from '../../../../web/src/shared/ui/date/date-time-picker'
import { Switch } from '../../../../web/src/shared/ui/form-controls'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field, timeValue } from '../../../../web/src/shared/ui/forms/form-data'
import { billingAmountPattern, settingInteger } from '../system/admin-settings-values'
import { catalogTiers } from './admin-billing'

function LimitField({name, label}: {name: string; label: string}) {
  const [unlimited, setUnlimited] = useState(false)
  return <div className="billing-limit">
    <div className="billing-duration-label"><span>{label}</span>
      <Switch label={t('admin.unlimited')} aria-label={t('admin.code.unlimitedLabel', {label})} checked={unlimited} onChange={event => setUnlimited(event.target.checked)} />
    </div>
    {!unlimited && <input type="number" name={name} aria-label={label} min={1} step={1} required defaultValue={1} />}
  </div>
}

export function NewCode({catalog, close, created}: {catalog: BillingCatalog; close: () => void; created: (code: RedemptionCode) => void}) {
  const {timezone} = usePreferences()
  const [kind, setKind] = useState('balance')
  const [expires, setExpires] = useState(false)
  const tiers = catalogTiers(catalog).filter(tier => !tier.archived)
  const [tierId, setTierId] = useState(tiers[0]?.id ?? '')
  const tier = kind === 'subscription' ? tiers.find(tier => tier.id === tierId) : undefined
  const containers = quota(tier?.containersJson)
  return <EditDialog title={t('admin.code.new')} close={close} submit={t('common.create')} save={async form => {
    const amount = field(form, 'amount')
    if (!tier && !/[1-9]/.test(amount)) throw new DisplayError(() => t('admin.code.invalidAmount'))
    const expiresAt = timeValue(form, 'expiresAt', timezone)
    if (expires && expiresAt <= Date.now()) throw new DisplayError(() => t('admin.code.invalidDeadline'))
    const {code} = await api.createRedemptionCode({code: {
      code: field(form, 'code'), tierId: tier?.id, amount, expiresAt,
      maxUses: form.has('maxUses') ? settingInteger(field(form, 'maxUses'), t('admin.code.maxUses'), 1n) : 0n,
      perAccount: form.has('perAccount') ? settingInteger(field(form, 'perAccount'), t('admin.code.maxPerUser'), 1n) : 0n,
    }})
    if (!code) throw new DisplayError(() => t('admin.code.missing'))
    created(code)
  }}>
    <label>{t('admin.code.custom')}<input name="code" maxLength={128} pattern="[A-Za-z0-9_\-]+" placeholder={t('admin.code.pattern')} /></label>
    <div className="panel-repeat">
      <label>{t('admin.code.reward')}<select value={kind} onChange={event => setKind(event.target.value)}>
        <option value="balance">{t('admin.balance')}</option><option value="subscription" disabled={!tiers.length}>{t('admin.subscription')}</option>
      </select></label>
      {tier ? <label>{t('admin.subscription.tier')}<select value={tierId} onChange={event => setTierId(event.target.value)}>
        {tiers.map(item => <option key={item.id} value={item.id}>{item.name} · {item.term}</option>)}
      </select></label> : <label>{t('admin.code.amount')}{catalog.currency && t('admin.currency', {currency: catalog.currency})}
        <input required name="amount" inputMode="decimal" pattern={billingAmountPattern} /></label>}
    </div>
    {containers && <p>{containers}</p>}
    <div className="panel-repeat">
      <LimitField name="maxUses" label={t('admin.code.maxUses')} />
      <LimitField name="perAccount" label={t('admin.code.maxPerUser')} />
    </div>
    <Switch label={t('admin.code.setDeadline')} checked={expires} onChange={event => setExpires(event.target.checked)} />
    {expires && <DateTimePicker name="expiresAt" label={t('admin.deadline')} mode="date-time" timezone={timezone} required />}
  </EditDialog>
}
