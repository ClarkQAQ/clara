import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { quota } from '@clara/containers/web/model'
import { t } from '../../../../web/src/shared/i18n'
import { toolLabels } from '@clara/billing/web/tool-rights'
import { useRef, useState } from 'react'
import { api } from '../../../../web/src/shared/api/api'
import { catalogTiers } from './admin-billing'
import { adminPlanLabel } from './admin-billing-values'
import { billingAmountPattern } from '../system/admin-settings-values'
import { billingAmountLabel, effectivePlan, subscriptionEndLabel } from '@clara/billing/web/billing-display'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { DataTable } from '../../../../web/src/shared/ui/forms/table'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import type { AdminBillingOverview } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { SettingsGroup } from '../../../../web/src/shared/ui/forms/settings-components'
import { formatBytes } from '../../../../web/src/shared/lib/format-bytes'

const operationLabels = {
  get open() { return t('admin.subscription.open') },
  get renew() { return t('admin.subscription.renew') },
  get change() { return t('admin.subscription.change') },
  get end() { return t('admin.subscription.end') },
}
type Operation = keyof typeof operationLabels
type SubscriptionChange = {operation: Operation; tierId?: string}

type AccountBillingProps = {
  accountId: string
  label: string
  view: 'balance' | 'subscription'
  close: () => void
  refresh: () => Promise<void>
}

export function AccountBillingDialog(props: AccountBillingProps) {
  const {accountId, label, view, close, refresh} = props
  const title = view === 'balance' ? t('admin.account.adjust') : t('admin.account.subscription')
  const panel = usePanel(async signal => {
    const [{overview}, catalog] = await Promise.all([
      api.getAccountBilling({accountId}, {signal}),
      view === 'balance' ? undefined : api.getBillingCatalog({admin: true}, {signal}).then(result => result.catalog),
    ])
    if (!overview?.billing) throw new DisplayError(() => t('admin.subscription.unavailable'))
    return {overview, tiers: catalogTiers(catalog).filter(tier => !tier.archived)}
  }, accountId)
  usePageChange(['billing', 'admin-billing'], () => void panel.refresh(true))
  const attempt = useRef<{input: string; id: string}>(null)
  async function save(change: SubscriptionChange | {balanceDelta: string}) {
    const input = JSON.stringify(change)
    if (attempt.current?.input !== input) attempt.current = {input, id: crypto.randomUUID()}
    await api.updateAccountBilling({...change, accountId, idempotencyKey: attempt.current.id})
    window.dispatchEvent(new Event('billing-changed'))
    await refresh()
  }

  if (!panel.data) return <Dialog title={title} close={close}><PanelStatus {...panel} /></Dialog>
  const {balance, currency} = panel.data.overview.billing!
  if (!currency) return <Dialog title={title} close={close}>
    <p role="status" className="subtle">{t('admin.subscription.noCurrency')}</p>
  </Dialog>
  if (view === 'subscription') return <SubscriptionEditor {...panel.data} label={label} close={close} save={save} />

  return <EditDialog title={title} className="admin-detail" close={close} submit={title} save={form => {
    const amount = field(form, 'balanceAmount')
    if (!/[1-9]/.test(amount)) throw new DisplayError(() => t('admin.balance.invalid'))
    return save({balanceDelta: field(form, 'balanceDirection') === 'debit' ? '-' + amount : amount})
  }}>
    <dl className="log-fields">
      <dt>{t('admin.account')}</dt><dd>{label}</dd>
      <dt>{t('admin.balance.current')}</dt><dd>{billingAmountLabel(balance, currency)}</dd>
    </dl>
    <div className="panel-repeat">
      <label>{t('admin.balance.direction')}<select name="balanceDirection">
        <option value="credit">{t('admin.balance.increase')}</option>
        <option value="debit">{t('admin.balance.decrease')}</option>
      </select></label>
      <label>{t('admin.balance.amount', {currency})}<input name="balanceAmount" inputMode="decimal" pattern={billingAmountPattern} required /></label>
    </div>
  </EditDialog>
}

function SubscriptionEditor({label, overview, tiers, close, save}: {
  label: string; overview: AdminBillingOverview; tiers: ReturnType<typeof catalogTiers>
  close: () => void; save: (change: SubscriptionChange) => Promise<void>
}) {
  const {timezone} = usePreferences()
  const {currency, subscription, rights} = overview.billing!
  const active = subscription?.active
  const available = active ? tiers.filter(tier => tier.id !== overview.tierId) : tiers
  const options: Operation[] = []
  if (active) {
    if (subscription.endsAt !== 0n) options.push('renew')
    if (available.length) options.push('change')
    options.push('end')
  } else if (available.length) options.push('open')
  const [operation, setOperation] = useState<Operation>(options[0])
  const [tierId, setTierId] = useState(available[0]?.id ?? '')
  const selecting = operation === 'open' || operation === 'change'

  const currentQuota = quota(overview.billing!.containersJson)
  const targetQuota = selecting && quota(available.find(tier => tier.id === tierId)?.containersJson)
  const summary = <dl className="log-fields">
    <dt>{t('admin.account')}</dt><dd>{label}</dd>
    <dt>{t('admin.subscription.currentTier')}</dt><dd>{adminPlanLabel(overview.billing) || t('admin.account.unsubscribed')}</dd>
    {active && <><dt>{t('admin.expires')}</dt><dd>{subscriptionEndLabel(subscription.endsAt, timezone)}</dd></>}
    {currentQuota && <><dt>{t('container.title')}</dt><dd>{currentQuota}</dd></>}
    {rights && <>
      <dt>{t('admin.storage')}</dt><dd>{rights.storageDisabled ? t('admin.unavailable') : rights.storageBytes ? formatBytes(rights.storageBytes) : t('admin.unlimited')}</dd>
      <dt>{t('admin.subscription.agent')}</dt><dd>{rights.personalAgent ? t('admin.available') : t('admin.unavailable')}</dd>
      {toolLabels(rights) && <><dt>{t('admin.tools')}</dt><dd>{toolLabels(rights)}</dd></>}
      <dt>{t('admin.subscription.models')}</dt><dd>{effectivePlan(overview.billing) ? rights.modelIds.join(t('shared.listSeparator')) || t('admin.subscription.allModels') : t('admin.subscription.standardModels')}</dd>
    </>}
  </dl>
  if (!options.length) return <Dialog title={t('admin.account.subscription')} className="admin-detail" close={close}>
    {summary}
    <p role="status" className="subtle">{t('admin.subscription.noTiers')}</p>
  </Dialog>

  return <EditDialog title={t('admin.account.subscription')} className="admin-detail" close={close} submit={operationLabels[operation]}
    save={() => save({operation, tierId: selecting ? tierId : undefined})}>
    {summary}
    {overview.windows.length > 0 && <SettingsGroup title={t('admin.subscription.quota')} headingLevel="h3">
      <DataTable variant="workspace" label={t('admin.subscription.quotas')} columns={['column.quota', 'column.amount', 'column.used', 'column.remaining']}
        rows={overview.windows.map(window => ({id: window.id, cells: [
          window.name, billingAmountLabel(window.amount, currency), billingAmountLabel(window.used, currency),
          billingAmountLabel(window.remaining, currency),
        ]}))} />
    </SettingsGroup>}
    {options.length > 1 && <label>{t('common.actions')}<select value={operation} onChange={event => setOperation(event.target.value as Operation)}>
      {options.map(option => <option key={option} value={option}>{operationLabels[option]}</option>)}
    </select></label>}
    {selecting && <label>{t('admin.subscription.tier')}
      <select value={tierId} required onChange={event => setTierId(event.target.value)}>
        {available.map(tier => <option key={tier.id} value={tier.id}>{tier.name} · {tier.term}</option>)}
      </select>
    </label>}
    {targetQuota && <p>{targetQuota}</p>}
    {operation === 'end' && <p>{t('admin.subscription.endWarning')}</p>}
    {operation === 'change' && <p>{t('admin.subscription.switchWarning')}</p>}
  </EditDialog>
}
