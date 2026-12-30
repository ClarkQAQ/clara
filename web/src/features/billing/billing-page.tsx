import { t } from '../../shared/i18n'
import { ArrowLeft, Settings2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import type { BillingOrder } from '../../rpc/cloud/v1/billing_pb'
import { Dialog } from '../../shared/ui/dialog'
import { PanelStatus, usePanel } from '../../shared/ui/forms/panels'
import { PageHeading, SettingsTabPanels, type PageHeadingProps } from '../../shared/ui/forms/settings-components'
import type { BillingSection } from '../settings/settings-route'
import { AutomaticOptions, type BillingOptions } from './automatic-options'
import { historyPages, loadBilling } from './billing-data'
import { billingUnits, nextBillingUpdate } from './billing-display'
import { BillingHistory } from './orders/billing-history'
import { BillingSummary, UsageOverview } from './billing-summary'
import { Checkout, type CheckoutInput } from './orders/checkout'
import { ManagePlan } from './manage-plan'
import { Storefront } from './subscription-card'
import { UsageAnalysis } from './usage/usage-analysis'
import './billing-page.css'

type BillingProps = {section: BillingSection; select: (tab: BillingSection) => void; heading: PageHeadingProps}
const usageTabs = [{id: 'overview', get label() { return t('billing.usage.overview') }}, {id: 'analysis', get label() { return t('billing.usage.analysis') }}] as const

export default function BillingPage(props: BillingProps | {close: () => void}) {
  const [plans, showPlans] = useState(false)
  const [manage, showManage] = useState(false)
  const [usage, setUsage] = useState<typeof usageTabs[number]['id']>('overview')
  const {data, busy, error, refresh} = usePanel(loadBilling)
  const [checkout, setCheckout] = useState<CheckoutInput>()
  const [options, setOptions] = useState<BillingOptions>()
  useEffect(() => {
    const pay = (event: Event) => setCheckout({order: (event as CustomEvent<BillingOrder>).detail})
    const reload = () => void refresh(true)
    window.addEventListener('billing-pay', pay)
    window.addEventListener('billing-changed', reload)
    window.addEventListener('focus', reload)
    return () => {
      window.removeEventListener('billing-pay', pay)
      window.removeEventListener('billing-changed', reload)
      window.removeEventListener('focus', reload)
    }
  }, [refresh])
  useEffect(() => {
    if (!data) return
    const {overview, preferences} = data
    const sub = overview.subscription
    const next = nextBillingUpdate(overview)
    const topupDue = preferences.autoTopup && billingUnits(overview.balance) < billingUnits(preferences.threshold)
    const renewalDue = preferences.autoRenew && !sub?.active
    const checking = topupDue || renewalDue || preferences.topupStatus === 'processing' || preferences.renewalStatus === 'processing'
    const delay = Math.min(next - Date.now() + 150, checking && preferences.providers.length ? 6000 : Infinity)
    if (!Number.isFinite(delay)) return
    const timeout = setTimeout(() => window.dispatchEvent(new Event('billing-changed')), Math.min(2147483647, Math.max(1000, delay)))
    return () => clearTimeout(timeout)
  }, [data])
  const status = <PanelStatus busy={busy && !data} error={error} refresh={refresh} />
  const viewPlans = () => showPlans(true)
  const topup = () => setCheckout({topup: true})
  const direct = 'close' in props
  const page = !direct && props.section
  const record = historyPages.find(item => item.id === page)
  return <>
    {!direct && <>
      <PageHeading {...props.heading} key={'heading-' + props.section} title={record?.label ?? props.heading.title}
        actions={record && <button type="button" className="chip" onClick={() => props.select('subscription')}><ArrowLeft />{t('billing.back')}</button>} />
      {page === 'usage' ? <SettingsTabPanels label={t('billing.usage')} tabs={usageTabs} active={usage} select={setUsage}>
        {usage === 'analysis' ? <UsageAnalysis /> : <>
          {status}
          {data && <UsageOverview data={data} viewPlans={viewPlans} topup={topup} configure={() => setOptions('topup')} />}
        </>}
      </SettingsTabPanels> : status}
      {data && page === 'subscription' && <BillingSummary data={data} select={props.select} topup={topup}
        redeem={() => setCheckout({redeem: true})} manage={() => showManage(true)} viewPlans={viewPlans} />}
      {record && <BillingHistory key={record.id} view={record.id} actions={record.id === 'orders' && data?.preferences.providers.includes('debug') &&
        <button type="button" className="chip" onClick={() => setOptions('debug')}><Settings2 />{t('billing.auto.testSettings')}</button>} />}
    </>}
    {data && manage && <ManagePlan data={data} close={() => showManage(false)} viewPlans={viewPlans} buy={setCheckout} />}
    {(plans || direct) && <Dialog className="plans-screen" title={t('billing.plan.upgrade')} hideTitle close={direct ? props.close : () => showPlans(false)}>
      {status}
      {data && <Storefront catalog={data.catalog} overview={data.overview} buy={setCheckout} />}
    </Dialog>}
    {data && checkout && <Checkout input={checkout} catalog={data.catalog} preferences={data.preferences} close={() => setCheckout(undefined)} />}
    {data && options && <AutomaticOptions mode={options} currency={data.catalog.currency} preferences={data.preferences}
      close={() => setOptions(undefined)} />}
  </>
}
