import { useEffect, useRef } from 'react'
import type { Account } from '../../../web/src/rpc/cloud/v1/accounts_pb'
import { PageHeading } from '../../../web/src/shared/ui/forms/settings-components'
import { AdminContainers } from '@clara/containers/web/admin-containers'
import { Accounts } from './accounts'
import type { AdminHeading } from './admin-components'
import { AdminFeedback } from './admin-feedback'
import { adminNav, type AdminSection } from './admin-route'
import { AdminBalances } from './billing/admin-balances'
import { AdminOrders } from './billing/admin-billing'
import { AdminSubscriptions } from './billing/admin-billing-settings'
import { AdminPaymentProviders } from './billing/admin-payment-providers'
import { AdminRedemptionCodes } from './billing/admin-redemption-codes'
import { Requests } from './logs/admin-logs'
import { Audit } from './logs/audit'
import { Models } from './models/admin-models'
import { ToolChannels } from './models/admin-tool-channels'
import { Channels } from './models/channels'
import { AdminBackup } from './system/admin-backup'
import { AdminBlobs } from './system/admin-blobs'
import { AdminRuntimeSettings } from './system/admin-runtime-settings'
import { Diagnostics } from './system/diagnostics'

const panels = {
  accounts: Accounts, channels: Channels, toolChannels: ToolChannels, models: Models, requests: Requests, feedback: AdminFeedback,
  audit: Audit, containers: AdminContainers, blobs: AdminBlobs, backup: AdminBackup, diagnostics: Diagnostics, subscriptions: AdminSubscriptions,
  balances: AdminBalances, redemptionCodes: AdminRedemptionCodes, orders: AdminOrders, paymentProviders: AdminPaymentProviders,
}

export function AdminPage({section,currentAccount,onAccount}: {section:AdminSection;currentAccount:string;onAccount:(account:Account)=>void}) {
  const title=adminNav().find(([key])=>key===section)![1]
  const heading=useRef<HTMLHeadingElement>(null)
  useEffect(()=>{heading.current?.focus({preventScroll:true})},[section])
  const renderHeading: AdminHeading = actions => <PageHeading title={title} headingRef={heading} actions={actions} />
  if (section === 'settings' || section === 'limits') return <section key={section} className="page-content settings-content admin-content admin-compact-content admin-runtime-content">
    {renderHeading()}
    <AdminRuntimeSettings section={section} title={title} />
  </section>

  const Panel=panels[section]
  return <section data-admin={section} className={'page-content settings-content admin-content' + (section === 'diagnostics' || section === 'backup' ? ' admin-compact-content' : '')}>
    <Panel key={section} currentAccount={currentAccount} onAccount={onAccount} heading={renderHeading} />
  </section>
}
