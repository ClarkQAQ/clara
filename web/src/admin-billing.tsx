import { useState } from 'react'
import { AdminRefreshButton, type AdminHeading } from './admin-components'
import { api } from './api'
import { BillingHistory } from './billing-history'
import { DisplayError } from './errors'
import { usePanel } from './panels'
import type { BillingCatalog } from './rpc/cloud/v1/billing_pb'
import './admin-billing.css'

export async function readBillingCatalog(signal: AbortSignal) {
  const {catalog} = await api.getBillingCatalog({admin: true}, {signal})
  if (!catalog?.base) throw new DisplayError('计费配置响应不完整')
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
