import { quota } from '@clara/containers/web/model'
import { t } from '../../../web/src/shared/i18n'
import { ChevronRight } from 'lucide-react'
import type { BillingOverview } from '../../../web/src/rpc/cloud/v1/billing_pb'
import { formatAccountTime } from '../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../web/src/shared/preferences/preferences-context'
import { SettingRow, SettingsGroup } from '../../../web/src/shared/ui/forms/settings-components'
import { historyPages, statusLabels, type BillingData } from './billing-data'
import { billingAmountLabel, billingBalanceLabel, effectivePlan, planLabel } from './billing-display'
import type { BillingSection } from '@clara/settings/web/settings-route'

function PlanRow({data: {overview, sub, renewalStatus}, action, open}: {data: BillingData; action: string; open: () => void}) {
  const {timezone} = usePreferences()
  const renew = renewalStatus === 'enabled'
  const end = sub?.endsAt ? formatAccountTime(sub.endsAt, timezone, {dateStyle: 'long'}) : ''
  const description = sub ? (end ? t(renew ? 'billing.plan.renewal' : 'billing.plan.expiry', {date: end}) : t('billing.plan.permanent')) :
    overview.subscription && t('billing.plan.ended', {name: overview.subscription.name})
  const detail = [description, quota(overview.containersJson)].filter(Boolean).join(' · ')
  return <SettingRow label={planLabel(overview) || t('billing.plan.none')} description={detail || undefined}>
    <button type="button" className="chip" onClick={open}>{action}</button>
  </SettingRow>
}

function Balance({overview}: {overview: BillingOverview}) {
  return <span title={billingAmountLabel(overview.balance, overview.currency)}>{billingBalanceLabel(overview.balance, overview.currency)}</span>
}

export function BillingSummary({data, manage, viewPlans, topup, redeem, select}: {
  data: BillingData; manage: () => void; viewPlans: () => void; topup: () => void; redeem: () => void; select: (tab: BillingSection) => void
}) {
  const canManage = data.sub || data.preferences.autoRenew
  return <div className="billing-summary">
    <SettingsGroup>
      <PlanRow data={data} action={canManage ? t('billing.manage') : t('billing.plan.view')} open={canManage ? manage : viewPlans} />
    </SettingsGroup>
    <SettingsGroup title={t('billing.balance')} actions={<>
      <button type="button" className="chip" onClick={redeem}>{t('billing.redemptionCode')}</button>
      <button type="button" className="chip" onClick={topup}>{t('billing.topup')}</button>
    </>}>
      <SettingRow label={<Balance overview={data.overview} />} />
    </SettingsGroup>
    <SettingsGroup title={t('billing.transactions')}>
      {historyPages.map(item => <button type="button" className="billing-history-link" key={item.id} onClick={() => select(item.id)}>
        {item.label}<ChevronRight />
      </button>)}
    </SettingsGroup>
  </div>
}

export function UsageOverview({data, viewPlans, topup, configure}: {
  data: BillingData; viewPlans: () => void; topup: () => void; configure: () => void
}) {
  const {overview, preferences: p} = data
  const {timezone} = usePreferences()
  const plan = effectivePlan(overview)
  const debug = p.providers.includes('debug')
  const money = (value: string) => billingAmountLabel(value, overview.currency)
  return <div className="billing-summary">
    <SettingsGroup title={t('billing.plan.current')}><PlanRow data={data} action={t('billing.plan.view')} open={viewPlans} /></SettingsGroup>
    <SettingsGroup title={t('billing.plan.limits')} className="usage-limits">
      {!plan || plan.balanceOnly ? <p>{t('billing.plan.balanceOnly')}</p> : plan.unlimited ? <p>{t('billing.plan.unlimited')}</p> :
        plan.windows.map((item, i) => <div key={i} className="usage-quota">
          <span>{item.name}</span>
          <div className="usage-line">
            <span>{item.resetsAt > 0n && t('billing.plan.resetDate', {date: formatAccountTime(item.resetsAt, timezone)})}</span>
            <span>{t('billing.plan.remaining', {percent: +item.remainingPercent.toFixed(1)})}</span>
          </div>
          <progress value={item.remainingPercent} max={100} aria-label={t('billing.plan.quota', {name: item.name})} />
        </div>)}
    </SettingsGroup>
    <SettingsGroup title={t('billing.balance')}>
      <SettingRow label={<Balance overview={overview} />}>
        <button type="button" className="chip" onClick={topup}>{t('billing.topup')}</button>
      </SettingRow>
      {(debug || p.topupStatus || p.autoTopup) && <SettingRow label={t('billing.auto.topup')}
        description={p.autoTopup ? t('billing.auto.summary', {threshold: money(p.threshold), target: money(p.target)}) : undefined}>
        <span>{statusLabels[!debug && p.autoTopup ? 'paused' : p.topupStatus] ?? t('billing.status.disabled')}</span>
        <button className="chip" type="button" onClick={configure}>{t('billing.manage')}</button>
      </SettingRow>}
    </SettingsGroup>
  </div>
}
