import { create } from '@bufbuild/protobuf'
import { useState } from 'react'
import { useAdminCatalog } from './admin-billing'
import { AdminRefreshButton, type AdminHeading } from '../admin-components'
import { billingAmountPattern } from '../system/admin-settings-values'
import { billingAmountLabel } from '../../billing/billing-display'
import { BillingHistory } from '../../billing/orders/billing-history'
import { ConfirmAction } from '../../../shared/ui/dialog'
import { DisplayError } from '../../../shared/errors/errors'
import { EditIcon, PlusIcon, TrashIcon } from '../../../shared/ui/openai-icons'
import { DataTable, RowActions } from '../../../shared/ui/forms/table'
import { EditDialog } from '../../../shared/ui/forms/edit-dialog'
import { field } from '../../../shared/ui/forms/form-data'
import { PanelStatus } from '../../../shared/ui/forms/panels'
import { BillingTopupSchema, type BillingTopup } from '../../../rpc/cloud/v1/billing_pb'
import { SettingsTabPanels } from '../../../shared/ui/forms/settings-components'

const tabs = [
  {id: 'entries', label: '余额流水'}, {id: 'topups', label: '充值档位'},
]

export function AdminBalances({heading}: {heading: AdminHeading}) {
  const [tab, setTab] = useState('entries')
  const [version, setVersion] = useState(0)
  const [edit, setEdit] = useState<BillingTopup>()
  const [remove, setRemove] = useState<BillingTopup>()
  const panel = useAdminCatalog()
  const catalog = panel.data
  const currency = catalog?.currency ? '（' + catalog.currency + '）' : ''
  return <>
    {heading(<>
      <AdminRefreshButton refresh={() => tab === 'topups' ? void panel.refresh() : setVersion(version + 1)} />
      {tab === 'topups' && <button type="button" className="primary" disabled={!catalog}
        onClick={() => setEdit(create(BillingTopupSchema))}><PlusIcon />新建充值档位</button>}
    </>)}
    <SettingsTabPanels label="余额管理" tabs={tabs} active={tab} select={setTab}>
      {tab === 'entries' && <BillingHistory version={version} view="balance" admin />}
      {tab === 'topups' && <>
        <PanelStatus {...panel} />
        {catalog && <DataTable label="充值档位" variant="workspace" columns={['实付金额', '到账金额', '操作']}
          rows={catalog.topups.map(item => ({
            id: item.id, cells: [
              billingAmountLabel(item.price, catalog.currency), billingAmountLabel(item.amount, catalog.currency),
              <RowActions label={'充值 ' + item.price + ' 的操作'} items={[
                {id: 'edit', label: '编辑', icon: <EditIcon />, action: () => setEdit(item)},
                {id: 'remove', label: '删除', icon: <TrashIcon />, action: () => setRemove(item), separated: true, danger: true},
              ]} />,
            ],
          }))} />}
      </>}
    </SettingsTabPanels>
    {catalog && edit && <EditDialog title={edit.id ? '编辑充值档位' : '新建充值档位'} close={() => setEdit(undefined)}
      save={async form => {
        const price = field(form, 'price')
        const amount = field(form, 'amount')
        if (!/[1-9]/.test(price) || !/[1-9]/.test(amount)) throw new DisplayError('充值金额和到账金额须大于零')
        const item = {...edit, id: edit.id || crypto.randomUUID(), price, amount}
        const topups = edit.id ? catalog.topups.map(row => row.id === edit.id ? item : row) : [...catalog.topups, item]
        await panel.save({...catalog, topups})
      }}>
      <div className="panel-repeat">
        <label>实付金额{currency}<input name="price" required inputMode="decimal" pattern={billingAmountPattern} defaultValue={edit.price} /></label>
        <label>到账金额{currency}<input name="amount" required inputMode="decimal" pattern={billingAmountPattern} defaultValue={edit.amount} /></label>
      </div>
    </EditDialog>}
    {catalog && remove && <ConfirmAction close={() => setRemove(undefined)} action={{
      title: '删除充值档位', label: '删除', danger: true,
      description: '删除实付 ' + billingAmountLabel(remove.price, catalog.currency) + '、到账 ' + billingAmountLabel(remove.amount, catalog.currency) + ' 的充值档位？',
      run: () => panel.save({...catalog, topups: catalog.topups.filter(row => row.id !== remove.id)}),
    }} />}
  </>
}
