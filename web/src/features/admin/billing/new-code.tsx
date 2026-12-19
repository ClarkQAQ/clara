import { useState } from 'react'
import type { BillingCatalog, RedemptionCode } from '../../../rpc/cloud/v1/billing_pb'
import { api } from '../../../shared/api/api'
import { DisplayError } from '../../../shared/errors/errors'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { DateTimePicker } from '../../../shared/ui/date/date-time-picker'
import { Switch } from '../../../shared/ui/form-controls'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field, timeValue } from '../../../shared/ui/forms/form-data'
import { billingAmountPattern, settingInteger } from '../system/admin-settings-values'
import { catalogTiers } from './admin-billing'

function LimitField({name, label}: {name: string; label: string}) {
  const [unlimited, setUnlimited] = useState(false)
  return <div className="billing-limit">
    <div className="billing-duration-label"><span>{label}</span>
      <Switch label="不限" aria-label={label + '不限'} checked={unlimited} onChange={event => setUnlimited(event.target.checked)} />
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
  return <EditDialog title="新建兑换码" close={close} submit="创建" save={async form => {
    const amount = field(form, 'amount')
    if (!tier && !/[1-9]/.test(amount)) throw new DisplayError('请输入大于零的兑换金额')
    const expiresAt = timeValue(form, 'expiresAt', timezone)
    if (expires && expiresAt <= Date.now()) throw new DisplayError('请选择晚于当前时间的截止时间')
    const {code} = await api.createRedemptionCode({code: {
      code: field(form, 'code'), tierId: tier?.id, amount, expiresAt,
      maxUses: form.has('maxUses') ? settingInteger(field(form, 'maxUses'), '总次数', 1n) : 0n,
      perAccount: form.has('perAccount') ? settingInteger(field(form, 'perAccount'), '每人次数', 1n) : 0n,
    }})
    if (!code) throw new DisplayError('未收到兑换码')
    created(code)
  }}>
    <label>自定义兑换码（可选）<input name="code" maxLength={128} pattern="[A-Za-z0-9_\-]+" placeholder="字母、数字、下划线或短横线" /></label>
    <div className="panel-repeat">
      <label>兑换内容<select value={kind} onChange={event => setKind(event.target.value)}>
        <option value="balance">余额</option><option value="subscription" disabled={!tiers.length}>订阅</option>
      </select></label>
      {tier ? <label>订阅档位<select value={tierId} onChange={event => setTierId(event.target.value)}>
        {tiers.map(item => <option key={item.id} value={item.id}>{item.name} · {item.term}</option>)}
      </select></label> : <label>兑换金额{catalog.currency && '（' + catalog.currency + '）'}
        <input required name="amount" inputMode="decimal" pattern={billingAmountPattern} /></label>}
    </div>
    <div className="panel-repeat">
      <LimitField name="maxUses" label="总次数" />
      <LimitField name="perAccount" label="每人次数" />
    </div>
    <Switch label="设置兑换截止时间" checked={expires} onChange={event => setExpires(event.target.checked)} />
    {expires && <DateTimePicker name="expiresAt" label="截止时间" mode="date-time" timezone={timezone} required />}
  </EditDialog>
}
