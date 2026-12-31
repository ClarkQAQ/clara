import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useState } from 'react'
import type { RedemptionCode } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { api } from '../../../../web/src/shared/api/api'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { formatAccountTime, shortDateTime } from '../../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { ConfirmAction, Dialog } from '../../../../web/src/shared/ui/dialog'
import { DataTable, RowActions } from '../../../../web/src/shared/ui/forms/table'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { Filters } from '../../../../web/src/shared/ui/forms/filters'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../../web/src/shared/ui/forms/paged-list'
import { PanelStatus, usePanel } from '../../../../web/src/shared/ui/forms/panels'
import { StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { CheckIcon, CopyIcon, PlusIcon } from '../../../../web/src/shared/ui/openai-icons'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'
import { billingAmountLabel } from '@clara/billing/web/billing-display'
import { BillingHistory } from '@clara/billing/web/orders/billing-history'
import { termLabel } from '@clara/billing/web/subscription-card'
import { AdminRefreshButton, type AdminHeading } from '../admin-components'
import { catalogTiers, readBillingCatalog } from './admin-billing'
import { NewCode } from './new-code'

function CodeStatus({item}: {item: RedemptionCode}) {
  if (item.disabled) return <StatusLabel>{t('admin.disabled')}</StatusLabel>
  if (item.expiresAt && item.expiresAt <= Date.now()) return <StatusLabel tone="warning">{t('admin.code.expired')}</StatusLabel>
  if (item.maxUses && item.used >= item.maxUses) return <StatusLabel>{t('admin.code.depleted')}</StatusLabel>
  return <StatusLabel tone="success">{t('admin.available')}</StatusLabel>
}

function CopyCode({code}: {code: string}) {
  const [copied, setCopied] = useState(false)
  const report = useErrorReporter()
  return <div className="billing-code">
    <code>{code}</code>
    <TooltipButton className="icon" label={t(copied ? 'admin.code.copied' : 'admin.code.copy', {code})} onClick={async () => {
      try {
        await navigator.clipboard.writeText(code)
        setCopied(true)
      } catch {
        report(new DisplayError(() => t('admin.code.copyFailed')))
      }
    }}>{copied ? <CheckIcon /> : <CopyIcon />}</TooltipButton>
  </div>
}

export function AdminRedemptionCodes({heading}: {heading: AdminHeading}) {
  const [search, setSearch] = useState('')
  const [creating, setCreating] = useState(false)
  const [result, setResult] = useState<RedemptionCode>()
  const [toggle, setToggle] = useState<RedemptionCode>()
  const [history, setHistory] = useState<RedemptionCode>()
  const {timezone} = usePreferences()
  const catalog = usePanel(readBillingCatalog)
  usePageChange('billing', () => void catalog.refresh(true))
  const panel = usePagedList({
    changes: 'admin-redemptions',
    key: search, first: 0n,
    load: (before, signal) => api.listRedemptionCodes({search, before}, {signal}),
    next: page => page.nextBefore,
    merge: (current, page, mode) => ({...page, codes: mergeListRows(current.codes, page.codes, mode, item => item.code)}),
  })
  const tiers = catalogTiers(catalog.data)
  function describe(item: RedemptionCode) {
    const tier = tiers.find(tier => tier.id === item.tierId)
    return item.tierId ? [tier?.name || item.tierId, termLabel(item.duration) || tier?.term].filter(Boolean).join(' · ')
      : billingAmountLabel(item.amount, catalog.data?.currency ?? '')
  }
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => {void catalog.refresh(); void panel.refresh()}} />
      <button type="button" className="primary" disabled={!catalog.data} onClick={() => setCreating(true)}><PlusIcon />{t('admin.code.new')}</button>
    </>)}
    <Filters variant="workspace" apply={form => {
      const value = field(form, 'search')
      if (value === search) void panel.refresh()
      else setSearch(value)
    }}>
      <label>{t('admin.code.search')}<input name="search" type="search" /></label>
    </Filters>
    {catalog.error && <PanelStatus {...catalog} />}
    <ListStatus {...panel} columns={6} />
    {panel.data && <DataTable label={t('admin.code.list')} variant="workspace" columns={['column.code', 'column.reward', 'column.usage', 'column.validUntil', 'column.status', 'column.actions']}
      rows={panel.data.codes.map(item => ({
        id: item.code, cells: [
          <CopyCode code={item.code} />, describe(item),
          <>{String(item.used)} / {item.maxUses ? String(item.maxUses) : t('admin.unlimited')}<small>{item.perAccount ? t('admin.code.perPerson', {count: item.perAccount}) : t('admin.code.unlimited')}</small></>,
          item.expiresAt ? formatAccountTime(item.expiresAt, timezone, shortDateTime) : t('admin.plan.lifetime'),
          <CodeStatus item={item} />,
          <RowActions label={t('admin.actions', {name: item.code})} items={[
            {id: 'history', label: t('admin.code.history'), action: () => setHistory(item)},
            {id: 'toggle', label: item.disabled ? t('common.enable') : t('admin.disable'), danger: !item.disabled, action: () => setToggle(item)},
          ]} />,
        ],
      }))} />}
    <ListContinuation {...panel} columns={6} />
    {creating && catalog.data && <NewCode catalog={catalog.data} close={() => setCreating(false)} created={item => {
      setResult(item)
      void panel.refresh()
    }} />}
    {result && <Dialog title={t('admin.code.created')} close={() => setResult(undefined)}>
      <div className="billing-code-result">
        <CopyCode code={result.code} />
        <p>{describe(result)}</p>
      </div>
    </Dialog>}
    {toggle && <ConfirmAction close={() => setToggle(undefined)} action={{
      title: toggle.disabled ? t('admin.code.enable') : t('admin.code.disable'), label: toggle.disabled ? t('common.enable') : t('admin.disable'), danger: !toggle.disabled,
      description: t('admin.code.toggle', {action: toggle.disabled ? t('common.enable') : t('admin.disable'), code: toggle.code}),
      run: async () => {
        await api.setRedemptionCodeStatus({code: toggle.code, disabled: !toggle.disabled})
        await panel.refresh()
      },
    }} />}
    {history && <Dialog className="billing-history-dialog" title={t('admin.code.history')} close={() => setHistory(undefined)}>
      <CopyCode code={history.code} />
      <BillingHistory admin code={history.code} view="orders" />
    </Dialog>}
  </>
}
