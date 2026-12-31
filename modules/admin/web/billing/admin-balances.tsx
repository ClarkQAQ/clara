import { t } from '../../../../web/src/shared/i18n'
import { create } from '@bufbuild/protobuf'
import { useState } from 'react'
import { useAdminCatalog } from './admin-billing'
import { AdminRefreshButton, type AdminHeading } from '../admin-components'
import { billingAmountPattern } from '../system/admin-settings-values'
import { billingAmountLabel } from '@clara/billing/web/billing-display'
import { BillingHistory } from '@clara/billing/web/orders/billing-history'
import { ConfirmAction } from '../../../../web/src/shared/ui/dialog'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { EditIcon, PlusIcon, TrashIcon } from '../../../../web/src/shared/ui/openai-icons'
import { DataTable, RowActions } from '../../../../web/src/shared/ui/forms/table'
import { EditDialog } from '../../../../web/src/shared/ui/forms/edit-dialog'
import { field } from '../../../../web/src/shared/ui/forms/form-data'
import { PanelStatus } from '../../../../web/src/shared/ui/forms/panels'
import { BillingTopupSchema, type BillingTopup } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { SettingsTabPanels } from '../../../../web/src/shared/ui/forms/settings-components'
import { TooltipButton } from '../../../../web/src/shared/ui/tooltip'

const tabs = [
  {id: 'entries', get label() { return t('admin.account.balanceHistory') }}, {id: 'topups', get label() { return t('admin.topup.tiers') }},
]

export function AdminBalances({heading}: {heading: AdminHeading}) {
  const [tab, setTab] = useState('entries')
  const [version, setVersion] = useState(0)
  const [edit, setEdit] = useState<BillingTopup>()
  const [remove, setRemove] = useState<BillingTopup>()
  const panel = useAdminCatalog()
  const catalog = panel.data
  const currency = catalog?.currency ? t('admin.currency', {currency: catalog.currency}) : ''
  return <>
    {heading(<>
      {tab === 'topups' && <TooltipButton className="primary" label={t('admin.topup.new')} disabled={!catalog}
        onClick={() => setEdit(create(BillingTopupSchema))}><PlusIcon /><span>{t('admin.topup.new')}</span></TooltipButton>}
      <AdminRefreshButton refresh={() => tab === 'topups' ? void panel.refresh() : setVersion(version + 1)} />
    </>)}
    <SettingsTabPanels label={t('admin.nav.balances')} tabs={tabs} active={tab} select={setTab}>
      {tab === 'entries' && <BillingHistory version={version} view="balance" admin />}
      {tab === 'topups' && <>
        <PanelStatus {...panel} />
        {catalog && <DataTable label={t('admin.topup.tiers')} variant="workspace" columns={['column.paid', 'column.credited', 'column.actions']}
          rows={catalog.topups.map(item => ({
            id: item.id, cells: [
              billingAmountLabel(item.price, catalog.currency), billingAmountLabel(item.amount, catalog.currency),
              <RowActions label={t('admin.topup.actions', {price: item.price})} items={[
                {id: 'edit', label: t('common.edit'), icon: <EditIcon />, action: () => setEdit(item)},
                {id: 'remove', label: t('common.delete'), icon: <TrashIcon />, action: () => setRemove(item), separated: true, danger: true},
              ]} />,
            ],
          }))} />}
      </>}
    </SettingsTabPanels>
    {catalog && edit && <EditDialog title={edit.id ? t('admin.topup.edit') : t('admin.topup.new')} close={() => setEdit(undefined)}
      save={async form => {
        const price = field(form, 'price')
        const amount = field(form, 'amount')
        if (!/[1-9]/.test(price) || !/[1-9]/.test(amount)) throw new DisplayError(() => t('admin.topup.invalid'))
        const item = {...edit, id: edit.id || crypto.randomUUID(), price, amount}
        const topups = edit.id ? catalog.topups.map(row => row.id === edit.id ? item : row) : [...catalog.topups, item]
        await panel.save({...catalog, topups})
      }}>
      <div className="panel-repeat">
        <label>{t('admin.topup.price')}{currency}<input name="price" required inputMode="decimal" pattern={billingAmountPattern} defaultValue={edit.price} /></label>
        <label>{t('admin.topup.amount')}{currency}<input name="amount" required inputMode="decimal" pattern={billingAmountPattern} defaultValue={edit.amount} /></label>
      </div>
    </EditDialog>}
    {catalog && remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: t('admin.topup.delete'), label: t('common.delete'), danger: true,
      description: t('admin.topup.confirmDelete', {price: billingAmountLabel(remove.price, catalog.currency), amount: billingAmountLabel(remove.amount, catalog.currency)}),
      run: () => panel.save({...catalog, topups: catalog.topups.filter(row => row.id !== remove.id)}),
    }} />}
  </>
}
