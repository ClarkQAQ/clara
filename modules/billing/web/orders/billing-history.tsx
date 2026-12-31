import { usePageChange } from '../../../../web/src/shared/api/page-events'
import { t } from '../../../../web/src/shared/i18n'
import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import type { BalanceEntry, BillingOrder } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { useErrorReporter } from '../../../../web/src/shared/errors/error-provider'
import { api } from '../../../../web/src/shared/api/api'
import { accountNameWithIdentity, accountReferenceLabel } from '@clara/account/web/account-identity'
import { formatAccountTime, shortDateTime } from '../../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { AsyncSelect, type DropdownOption } from '../../../../web/src/shared/ui/dropdown'
import { DataTable } from '../../../../web/src/shared/ui/forms/table'
import { field, timeValue } from '../../../../web/src/shared/ui/forms/form-data'
import { Filters, TimeRange } from '../../../../web/src/shared/ui/forms/filters'
import { ListContinuation, ListStatus, mergeListRows, usePagedList } from '../../../../web/src/shared/ui/forms/paged-list'
import { billingAmountLabel, toolKindLabels, toolQuantityLabel } from '../billing-display'
import { OrderDetail, OrderState } from './order-detail'
import { orderKindLabels, orderStateLabels, purchaseKindLabels, refundStateLabels } from './order-labels'
import { termLabel } from '../subscription-card'
import './billing-history.css'

export const balanceKindLabels = (): Record<string, string> => ({
  adjustment: t('billing.activity.adjustment'), model: t('billing.activity.model'), ...toolKindLabels, recharge: t('billing.activity.topup'), redeem: t('billing.redemptionCode'), refund: t('billing.refund'),
})

function Options({labels}: {labels: Record<string, string>}) {
  return <>
    <option value="">{t('common.all')}</option>
    {Object.entries(labels).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
  </>
}

function AccountFilter() {
  const id = useId()
  const [selected, setSelected] = useState<DropdownOption>()
  const cursors = useRef<string[]>([])
  return <div className="billing-account-filter">
    <label htmlFor={id}>{t('billing.account')}</label>
    <input type="hidden" name="accountId" value={selected?.value ?? ''} />
    <AsyncSelect id={id} label={t('billing.account')} sourceKey="billing-account" selected={selected} change={setSelected} placeholder={t('billing.allAccounts')}
      load={async (search, offset, signal) => {
        const {accounts, nextCursor} = await api.listAccounts({search, cursor: cursors.current[offset]}, {signal})
        if (!signal.aborted) cursors.current[offset + 1] = nextCursor
        const options = accounts.map(account => ({value: account.id, label: accountNameWithIdentity(account)}))
        if (!offset) options.unshift({value: '', label: t('billing.allAccounts')})
        return {options, total: options.length, nextOffset: nextCursor ? offset + 1 : undefined}
      }} />
  </div>
}

type HistoryProps = {admin?: boolean; accountId?: string; code?: string; version?: number; view: 'orders' | 'balance' | 'redemptions'; actions?: ReactNode}

type HistoryPage = {entries: BalanceEntry[]; orders: BillingOrder[]; nextCursor: string}

function billingAccountLabel(row: BalanceEntry | BillingOrder) {
  return row.accountReference ? accountReferenceLabel(row.accountReference) : row.accountId
}

export function BillingHistory({admin = false, accountId = '', code = '', version, view, actions}: HistoryProps) {
  const {timezone} = usePreferences()
  const [filter, setFilter] = useState({accountId: '', kind: '', state: '', from: 0n, until: 0n, id: '', code: ''})
  const [detail, setDetail] = useState<BalanceEntry | BillingOrder>()
  const [returnError, setReturnError] = useState<unknown>()
  const report = useErrorReporter()
  useEffect(() => {
    if (admin || view !== 'orders') return
    const id = new URLSearchParams(window.location.search).get('out_trade_no')
    if (!id) return
    const controller = new AbortController()
    const {signal} = controller
    async function restoreOrder(number: string) {
      try {
        const {order} = await api.manageBillingPayment({id: number, action: 'refresh'}, {signal})
        if (signal.aborted) return
        setDetail(order)
        window.dispatchEvent(new Event('billing-changed'))
      } catch (error) {
        if (signal.aborted) return
        const {orders} = await api.listBillingOrders({id: number}, {signal})
        if (signal.aborted) return
        if (!orders[0]) throw error
        setReturnError(error)
        setDetail(orders[0])
      }
      window.history.replaceState(window.history.state, '', window.location.pathname)
    }
    void restoreOrder(id).catch(error => {
      if (!signal.aborted) report(error)
    })
    return () => controller.abort()
  }, [admin, view, report])
  const [revision, setRevision] = useState(0)
  const balance = view === 'balance'
  const redemptions = view === 'redemptions' || !!code
  const showAccount = admin && !accountId
  const query = {admin, accountId: accountId || filter.accountId, kind: view === 'redemptions' ? 'redeem' : filter.kind}
  const columns = (redemptions ? (code ? 3 : 4) : 5) + Number(showAccount)
  async function loadPage(cursor: string, signal: AbortSignal): Promise<HistoryPage> {
    if (balance) {
      const {entries, nextCursor} = await api.listBalanceEntries({
        ...query, from: filter.from, until: filter.until, cursor,
      }, {signal})
      return {entries, orders: [], nextCursor}
    }
    const {orders, nextBefore} = await api.listBillingOrders({
      ...query, excludeRedemptions: !admin && view === 'orders', code: code || filter.code,
      state: code ? 'succeeded' : filter.state, id: filter.id, before: BigInt(cursor),
    }, {signal})
    return {orders, entries: [], nextCursor: nextBefore ? String(nextBefore) : ''}
  }
  const panel = usePagedList<HistoryPage, string>({
    key: JSON.stringify([query, view, code, filter.code, filter.id, filter.state, String(filter.from), String(filter.until), revision, version]),
    first: '',
    async load(cursor, signal, current) {
      const page = await loadPage(cursor, signal)
      if (!current || !page.nextCursor) return page
      // Refresh mutable orders through the loaded range. Ledger entries only need to overlap.
      const known = new Set(current.entries.map(row => row.id))
      const needsMore = (batch: HistoryPage) => balance
        ? !batch.entries.some(row => known.has(row.id))
        : current.orders.length > 0 && BigInt(batch.nextCursor) > BigInt(current.nextCursor)
      let batch = page
      while (batch.nextCursor && needsMore(batch)) {
        const next = await loadPage(batch.nextCursor, signal)
        if (next.nextCursor === batch.nextCursor) break
        page.entries.push(...next.entries)
        page.orders.push(...next.orders)
        batch = next
      }
      return {...page, nextCursor: batch.nextCursor}
    },
    next: page => page.nextCursor,
    merge(current, page, mode) {
      if (mode === 'refresh' && !balance) return page
      return {
        entries: mergeListRows(current.entries, page.entries, mode, row => row.id),
        orders: mergeListRows(current.orders, page.orders, mode, row => row.id),
        nextCursor: mode === 'append' ? page.nextCursor : current.nextCursor,
      }
    },
  })
  const {refresh} = panel
  usePageChange('admin-billing', () => void refresh(true), admin)
  useEffect(() => {
    const reload = () => void refresh(true)
    window.addEventListener('billing-changed', reload)
    return () => {
      window.removeEventListener('billing-changed', reload)
    }
  }, [refresh])

  function closeDetail() {
    setDetail(undefined)
    setReturnError(undefined)
  }
  const accountColumn = showAccount ? ['column.account'] as const : []
  return <div className="billing-history" onKeyDown={event => {
    if ((code || accountId) && detail && event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      setDetail(undefined)
    }
  }}>
    {!redemptions && <Filters variant="workspace" actions={actions} advanced={balance
      ? <TimeRange from={filter.from} until={filter.until} />
      : <><label>{t('billing.order.number')}<input type="search" name="id" /></label>
        {admin && <label>{t('billing.redemptionCode')}<input name="code" /></label>}</>}
      apply={data => {
        setFilter({
          accountId: field(data, 'accountId'), kind: field(data, 'kind'), state: field(data, 'state'),
          from: timeValue(data, 'from', timezone, filter.from), until: timeValue(data, 'until', timezone, filter.until),
          id: field(data, 'id'), code: field(data, 'code'),
        })
        setRevision(value => value + 1)
      }}>
      {showAccount && <AccountFilter />}
      <label>{t('billing.type')}<select name="kind"><Options labels={balance ? balanceKindLabels() : admin ? orderKindLabels() : purchaseKindLabels} /></select></label>
      {!balance && <label>{t('common.status')}<select name="state"><Options labels={orderStateLabels} /></select></label>}
    </Filters>}
    <ListStatus {...panel} columns={columns} />
    {balance && panel.data && <DataTable variant="workspace" label={t('billing.activity.history')}
      columns={['column.kind', ...accountColumn, 'column.change', 'column.newBalance', 'column.time', 'column.actions']}
      rows={panel.data.entries.map(entry => ({
        id: entry.id,
        cells: [
          <><strong>{balanceKindLabels()[entry.kind] || entry.kind}</strong>{entry.modelAlias && <small>{entry.modelAlias}</small>}
            {toolKindLabels[entry.kind] && <small>{toolQuantityLabel(entry.kind, entry.quantity)}</small>}</>,
          ...(showAccount ? [billingAccountLabel(entry)] : []),
          <span className="billing-movement" data-credit={!entry.delta.startsWith('-')}>
            {entry.delta.startsWith('-') ? '' : '+'}{billingAmountLabel(entry.delta, entry.currency)}
          </span>,
          billingAmountLabel(entry.balanceAfter, entry.currency), formatAccountTime(entry.createdAt, timezone, shortDateTime),
          <button type="button" className="workspace-row-detail" onClick={() => setDetail(entry)}>{t('billing.details')}</button>,
        ],
      }))} />}
    {!balance && panel.data && <DataTable variant="workspace" label={redemptions ? t('billing.activity.redemptions') : t('billing.order.list')}
      columns={[...(view === 'redemptions' ? ['column.code'] as const : []), redemptions ? 'column.reward' : 'column.order', ...accountColumn, ...(redemptions ? [] : ['column.due', 'column.status'] as const), 'column.time', 'column.actions']}
      rows={panel.data.orders.map(order => ({
        id: order.id, cells: [
          ...(view === 'redemptions' ? [order.code] : []),
          <><strong>{order.tierName || (redemptions ? t('billing.balance') : orderKindLabels()[order.kind])}</strong>
            <small>{order.tierName && !redemptions && orderKindLabels()[order.kind] + ' · '}
              {order.tierName ? termLabel(order.duration) : billingAmountLabel(order.amount, order.currency)}</small></>,
          ...(showAccount ? [billingAccountLabel(order)] : []),
          ...(redemptions ? [] : [order.kind === 'redeem' ? '—' : billingAmountLabel(order.due, order.currency),
            <><OrderState order={order} />{order.refundState && <small>{refundStateLabels[order.refundState]}</small>}</>]),
          formatAccountTime(order.createdAt, timezone, shortDateTime),
          <button type="button" className="workspace-row-detail" onClick={() => setDetail(order)}>{t('billing.details')}</button>,
        ],
      }))} />}
    <ListContinuation {...panel} columns={columns} />
    {detail && <Dialog title={'delta' in detail ? t('billing.activity.details') : t('billing.order.details')} close={closeDetail} className="admin-detail">
      {'delta' in detail ? <dl className="log-fields">
        <dt>{t('billing.type')}</dt><dd>{balanceKindLabels()[detail.kind]}</dd>
        {admin && <><dt>{t('billing.accountId')}</dt><dd>{detail.accountId}</dd></>}
        <dt>{t('billing.activity.change')}</dt><dd>{billingAmountLabel(detail.delta, detail.currency)}</dd>
        <dt>{t('billing.activity.newBalance')}</dt><dd>{billingAmountLabel(detail.balanceAfter, detail.currency)}</dd>
        {detail.modelAlias && <><dt>{toolKindLabels[detail.kind] ? t('billing.tool') : t('billing.model')}</dt><dd>{detail.modelAlias}</dd></>}
        {toolKindLabels[detail.kind] && <><dt>{t('billing.usage.billable')}</dt><dd>{toolQuantityLabel(detail.kind, detail.quantity)}</dd></>}
        {detail.reference && <><dt>{t('billing.activity.related')}</dt><dd>{detail.reference}</dd></>}
        <dt>{t('billing.time')}</dt><dd>{formatAccountTime(detail.createdAt, timezone)}</dd>
      </dl> : <OrderDetail order={detail} admin={admin} close={closeDetail} initialError={returnError} />}
    </Dialog>}
  </div>
}
