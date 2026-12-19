import { CreditCard } from 'lucide-react'
import { useState } from 'react'
import { api } from '../../shared/api/api'
import { errorMessage } from '../../shared/errors/errors'
import { formatAccountTime } from '../../shared/lib/account-time'
import { usePreferences } from '../../shared/preferences/preferences-context'
import { Dialog } from '../../shared/ui/dialog'
import { Switch } from '../../shared/ui/form-controls'
import { statusLabels, type BillingData } from './billing-data'
import { billingAmountLabel, planLabel, subscriptionEndLabel } from './billing-display'
import type { CheckoutInput } from './orders/checkout'
import { tierPurchase } from './subscription-card'

export function ManagePlan({data: {overview, sub, preferences: p, renewable, autoAvailable, renewalStatus}, close, viewPlans, buy}: {
  data: BillingData; close: () => void; viewPlans: () => void; buy: (input: CheckoutInput) => void
}) {
  const {timezone} = usePreferences()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const monthly = renewable?.defaultDuration === 'monthly'
  async function toggle(enabled: boolean) {
    setBusy(true)
    setError('')
    try {
      await api.updateBillingPreferences({section: 'renew', preferences: {...p, autoRenew: enabled,
        offerId: renewable ? tierPurchase(renewable).offerId : p.offerId}})
      window.dispatchEvent(new Event('billing-changed'))
    } catch (reason) {setError(errorMessage(reason))} finally {setBusy(false)}
  }
  return <Dialog title="管理套餐" hideTitle className="manage-plan" close={close} closeDisabled={busy}>
    <CreditCard aria-hidden="true" />
    <h2>管理套餐</h2>
    <dl>
      <div><dt>你的套餐</dt><dd>{planLabel(overview) || '未订阅'}</dd></div>
      {sub && <>
        <div><dt>生效时间</dt><dd>{formatAccountTime(sub.startsAt, timezone)}</dd></div>
        <div><dt>到期时间</dt><dd>{subscriptionEndLabel(sub.endsAt, timezone)}</dd></div>
      </>}
      {renewable && <div><dt>续费金额</dt><dd>{billingAmountLabel(renewable.price, overview.currency)}{monthly ? ' / 月' : ' · 永久'}</dd></div>}
      {(autoAvailable || p.autoRenew || renewalStatus) && <div><dt>自动续费</dt><dd>
        {statusLabels[renewalStatus] ?? '已关闭'}
        <Switch label="自动续费" visuallyHiddenLabel checked={p.autoRenew} disabled={busy || (!autoAvailable && !p.autoRenew)}
          onChange={event => void toggle(event.currentTarget.checked)} />
      </dd></div>}
    </dl>
    {error && <p role="alert" className="danger">{error}</p>}
    <div className="dialog-actions">
      {renewable && <button type="button" className="chip" disabled={busy} onClick={() => buy(tierPurchase(renewable))}>{monthly ? '续费' : '转为永久'}</button>}
      <button type="button" className="primary" disabled={busy} onClick={viewPlans}>查看套餐</button>
    </div>
  </Dialog>
}
