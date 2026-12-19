import { useState } from 'react'
import { AdminRefreshButton, type AdminHeading } from '../admin-components'
import { api } from '../../../shared/api/api'
import { BillingHistory } from '../../billing/orders/billing-history'
import { DisplayError } from '../../../shared/errors/errors'
import { usePanel } from '../../../shared/ui/forms/panels'
import type { BillingCatalog } from '../../../rpc/cloud/v1/billing_pb'
import { termLabel, tierName } from '../../billing/subscription-card'
import './admin-billing.css'

export function catalogTiers(catalog?: BillingCatalog) {
  if (catalog?.tiers.length) return catalog.tiers.map(tier => ({
    id: tier.id, name: tier.name, term: termLabel(tier.defaultDuration), archived: tier.archived,
  }))
  return catalog?.plans.flatMap(plan => plan.tiers.map(tier => ({
    id: tier.id, name: tierName(plan, tier), term: termLabel(plan.term), archived: plan.archived,
  }))) ?? []
}

export async function readBillingCatalog(signal: AbortSignal) {
  const {catalog} = await api.getBillingCatalog({admin: true}, {signal})
  if (!catalog) throw new DisplayError('计费配置响应不完整')
  return catalog
}

export function useAdminCatalog() {
  const panel = usePanel(readBillingCatalog)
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
