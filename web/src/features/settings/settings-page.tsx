import { t } from '../../shared/i18n'
import { lazy, Suspense, useCallback } from 'react'
import type { Account } from '../../rpc/cloud/v1/accounts_pb'
import { AccountDetails } from './account/account'
import { AccountSecurity } from './account/account-security'
import { AccountSecurityHistory } from './account/account-activity'
import { AccountSessions } from './account/account-sessions'
import type { SecurityReturn } from '../auth/account-security-auth'
import { PageHeading } from '../../shared/ui/forms/settings-components'
import { settingsTitle } from './settings-navigation'
import { isBillingSection, type SettingsSection } from './settings-route'
import { PwaSettings } from '../../app/pwa/pwa-settings'
import { VoiceSettings } from './voice-settings'
import { Appearance } from './appearance/appearance'
import { Storage } from './storage'
import { GlobalInstructions, ImportantMemory } from './global-instructions'
import { GeneralSettings } from './general-settings'
import { ComposerSettings } from '../chat/composer/composer-settings'
import { Connections } from '../connections/connections'
import type { ErrorHandler } from '../../shared/errors/error-handler'

const Containers = lazy(() => import('../containers/containers'))
export const BillingPage = lazy(() => import('../billing/billing-page'))

export function SettingsPage({ report, section, openFiles, openSetting, account, subscriptionName, updateAccount, revokeCurrent, securityReturn, consumeSecurityReturn }: {
  section: SettingsSection; openFiles: () => void; report: ErrorHandler
  openSetting: (section: SettingsSection) => void
  subscriptionName?: string
  account: Account; updateAccount: (account: Account) => void; revokeCurrent: (revoked?: boolean) => Promise<void>
  securityReturn?: SecurityReturn; consumeSecurityReturn: () => void
}) {
  const headingRef = useCallback((node: HTMLHeadingElement | null) => {
    node?.focus({preventScroll: true})
  }, [])
  const heading = {title: settingsTitle(section), headingRef}
  if (isBillingSection(section)) return <section className="page-content settings-content billing-page">
    <Suspense fallback={<p role="status">{t('common.loading')}</p>}>
      <BillingPage section={section} select={openSetting} heading={heading} />
    </Suspense>
  </section>
  const accountActions = {account, updateAccount, revokeCurrent, securityReturn, consumeSecurityReturn}
  return <section className="page-content settings-content">
    {section === 'devices' ? <Connections report={report} heading={heading} /> : <PageHeading {...heading} />}
    {section==='personalization' && <>
      <GlobalInstructions />
      <ImportantMemory />
      <ComposerSettings report={report} />
      <VoiceSettings report={report} />
    </>}
    {section==='appearance' && <Appearance />}
    {section === 'containers' && <Suspense fallback={<p role="status">{t('common.loading')}</p>}><Containers /></Suspense>}
    {section==='storage' && <Storage openFiles={openFiles} report={report} />}
    {section==='general' && <>
      <GeneralSettings />
      <PwaSettings />
    </>}
    {section==='account' && <AccountDetails {...accountActions} plans={() => openSetting('subscription')} subscriptionName={subscriptionName} />}
    {(section==='security' || section==='securityPassword' || section==='securityPasskeys') &&
      <AccountSecurity {...accountActions} open={openSetting} section={section} />}
    {section==='securitySessions' && <AccountSessions accountId={account.id} revokeCurrent={revokeCurrent} />}
    {section==='securityHistory' && <AccountSecurityHistory key={account.id} />}
  </section>
}
