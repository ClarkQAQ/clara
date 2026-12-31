import { useErrorMessage } from '../../../web/src/shared/errors/use-error-message'
import { quota } from '@clara/containers/web/model'
import { t } from '../../../web/src/shared/i18n'
import { CreditCard } from 'lucide-react'
import { useState } from 'react'
import { api } from '../../../web/src/shared/api/api'
import { formatAccountTime } from '../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { Dialog } from '../../../web/src/shared/ui/dialog'
import { Switch } from '../../../web/src/shared/ui/form-controls'
import { statusLabels, type BillingData } from './billing-data'
import { billingAmountLabel, planLabel, subscriptionEndLabel } from './billing-display'
import type { CheckoutInput } from './orders/checkout'
import { tierPurchase } from './subscription-card'

export function ManagePlan({data: {overview, sub, preferences: p, renewable, autoAvailable, renewalStatus}, close, viewPlans, buy}: {
  data: BillingData; close: () => void; viewPlans: () => void; buy: (input: CheckoutInput) => void
}) {
  const {timezone} = usePreferences()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useErrorMessage()
  const containers = quota(overview.containersJson)
  const monthly = renewable?.defaultDuration === 'monthly'
  async function toggle(enabled: boolean) {
    setBusy(true)
    setError(undefined)
    try {
      await api.updateBillingPreferences({section: 'renew', preferences: {...p, autoRenew: enabled,
        offerId: renewable ? tierPurchase(renewable).offerId : p.offerId}})
      window.dispatchEvent(new Event('billing-changed'))
    } catch (reason) {setError(reason)} finally {setBusy(false)}
  }
  return <Dialog title={t('billing.plan.manage')} hideTitle className="manage-plan" close={close} closeDisabled={busy}>
    <CreditCard aria-hidden="true" />
    <h2>{t('billing.plan.manage')}</h2>
    <dl>
      <div><dt>{t('billing.plan.yours')}</dt><dd>{planLabel(overview) || t('billing.plan.none')}</dd></div>
      {containers && <div><dt>{t('container.title')}</dt><dd>{containers}</dd></div>}
      {sub && <>
        <div><dt>{t('billing.plan.starts')}</dt><dd>{formatAccountTime(sub.startsAt, timezone)}</dd></div>
        <div><dt>{t('billing.plan.expires')}</dt><dd>{subscriptionEndLabel(sub.endsAt, timezone)}</dd></div>
      </>}
      {renewable && <div><dt>{t('billing.plan.renewalAmount')}</dt><dd>{t(monthly ? 'billing.plan.monthlyPrice' : 'billing.plan.lifetimePrice', {amount: billingAmountLabel(renewable.price, overview.currency)})}</dd></div>}
      {(autoAvailable || p.autoRenew || renewalStatus) && <div><dt>{t('billing.plan.autoRenew')}</dt><dd>
        {statusLabels[renewalStatus] ?? t('billing.status.disabled')}
        <Switch label={t('billing.plan.autoRenew')} visuallyHiddenLabel checked={p.autoRenew} disabled={busy || (!autoAvailable && !p.autoRenew)}
          onChange={event => void toggle(event.currentTarget.checked)} />
      </dd></div>}
    </dl>
    {error && <p role="alert" className="danger">{error}</p>}
    <div className="dialog-actions">
      {renewable && <button type="button" className="chip" disabled={busy} onClick={() => buy(tierPurchase(renewable))}>{monthly ? t('billing.plan.renew') : t('billing.plan.toLifetime')}</button>}
      <button type="button" className="primary" disabled={busy} onClick={viewPlans}>{t('billing.plan.view')}</button>
    </div>
  </Dialog>
}
