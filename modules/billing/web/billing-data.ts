import { t } from '../../../web/src/shared/i18n'
import { api } from '../../../web/src/shared/api/api'
import { DisplayError } from '../../../web/src/shared/errors/errors'
import { billingSections } from '@clara/settings/web/settings-route'

export async function loadBilling(signal: AbortSignal) {
  const [{catalog}, {overview}, {preferences}] = await Promise.all([
    api.getBillingCatalog({}, {signal}), api.getMyBillingOverview({}, {signal}), api.getBillingPreferences({}, {signal}),
  ])
  if (!catalog || !overview || !preferences) throw new DisplayError(() => t('billing.unavailable'))
  const sub = overview.subscription?.active ? overview.subscription : undefined
  const plan = catalog.plans.find(plan => plan.tiers.some(t => t.id === sub?.tierId))
  const tier = plan?.tiers.find(t => t.id === sub?.tierId)
  const renewable = sub?.endsAt && tier?.price ? tier : undefined
  const autoAvailable = sub?.monthly && preferences.providers.includes('debug') && renewable?.defaultDuration === 'monthly'
  const paused = preferences.autoRenew && (!autoAvailable || preferences.renewalPrice !== renewable?.price)
  const renewalStatus = paused ? 'paused' : preferences.renewalStatus
  return {catalog, overview, preferences, sub, renewable, autoAvailable, renewalStatus}
}

export type BillingData = Awaited<ReturnType<typeof loadBilling>>
export const historyPages = billingSections.filter(item => item.id !== 'usage' && item.id !== 'subscription')

export const statusLabels: Record<string, string> = {
  get enabled() { return t('billing.status.enabled') },
  get paused() { return t('billing.status.paused') },
  get failed() { return t('billing.status.failedCharge') },
  get expired() { return t('billing.status.expired') },
  get processing() { return t('billing.status.processing') },
}
