import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import { AdminRefreshButton, type AdminHeading } from '../admin-components'
import { api } from '../../../../web/src/shared/api/api'
import { BillingHistory } from '@clara/billing/web/orders/billing-history'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { usePanel } from '../../../../web/src/shared/ui/forms/panels'
import type { BillingCatalog } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { termLabel, tierName } from '@clara/billing/web/subscription-card'
import './admin-billing.css'

export function catalogTiers(catalog?: BillingCatalog) {
  return catalog?.plans.flatMap(plan => plan.tiers.map(tier => ({
    id: tier.id, containersJson: tier.containersJson, name: tierName(plan, tier), term: termLabel(plan.term), archived: plan.archived,
  }))) ?? []
}

export async function readBillingCatalog(signal: AbortSignal) {
  const {catalog} = await api.getBillingCatalog({admin: true}, {signal})
  if (!catalog) throw new DisplayError(() => t('admin.billing.incomplete'))
  return catalog
}

export function useAdminCatalog() {
  const panel = usePanel(readBillingCatalog)
  usePageChange('billing', () => void panel.refresh(true))
  async function save(catalog: BillingCatalog) {
    await api.updateBillingCatalog({catalog})
    window.dispatchEvent(new Event('billing-changed'))
    await panel.refresh(true)
  }
  return {...panel, save}
}

export function AdminOrders({heading}: {heading: AdminHeading}) {
  const [version, setVersion] = useState(0)
  return <>
    {heading(<AdminRefreshButton refresh={() => setVersion(version + 1)} />)}
    <BillingHistory version={version} admin view="orders" />
  </>
}
