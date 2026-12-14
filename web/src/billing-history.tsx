import { Fragment, useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { accountIdentity, accountName } from './account-identity'
import { formatAccountTime, shortDateTime } from './account-time'
import { api } from './api'
import { billingAmountLabel, subscriptionEndLabel, toolKindLabels, toolQuantityLabel } from './billing-display'
import { Dialog } from './dialog'
import { AsyncSelect, type DropdownOption } from './dropdown'
import { DataTable, field, Filters, Pager, PanelStatus, timeValue, TimeRange, usePagination, usePanel } from './panels'
import { usePreferences } from './preferences'
import type { BalanceEntry, BillingOrder } from './rpc/cloud/v1/billing_pb'
import { StatusLabel } from './settings-components'
import { termLabel } from './subscription-card'
import './billing-history.css'

export const balanceKindLabels: Record<string, string> = {
  adjustment: '管理员调账', model: '模型消费', ...toolKindLabels, recharge: '余额充值', redeem: '兑换码', refund: '退款',
}
const purchaseKindLabels = {subscription: '购买订阅', recharge: '余额充值'}
export const orderKindLabels: Record<string, string> = {...purchaseKindLabels, redeem: '兑换码'}
export const orderStateLabels: Record<string, string> = {
  pending: '待支付', processing: '处理中', succeeded: '已完成', failed: '失败', canceled: '已取消', expired: '已过期',
}
export const refundStateLabels: Record<string, string> = {
  pending: '退款中', succeeded: '已原路退回', balance: '已退至余额', mixed: '已分笔退款',
}
const operationLabels: Record<string, string> = {open: '开通订阅', renew: '续期', change: '更换档位'}

function Options({labels}: {labels: Record<string, string>}) {
  return <>
    <option value="">全部</option>
    {Object.entries(labels).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
  </>
}

function AccountFilter() {
  const id = useId()
  const [selected, setSelected] = useState<DropdownOption>()
  const cursors = useRef<string[]>([])
  return <div className="billing-account-filter">
    <label htmlFor={id}>账号</label>
    <input type="hidden" name="accountId" value={selected?.value ?? ''} />
    <AsyncSelect id={id} label="账号" sourceKey="billing-account" selected={selected} change={setSelected} placeholder="全部账号"
      load={async (search, offset, signal) => {
        const {accounts, nextCursor} = await api.listAccounts({search, cursor: cursors.current[offset]}, {signal})
        if (!signal.aborted) cursors.current[offset + 1] = nextCursor
        const options = accounts.map(account => {
          const name = accountName(account)
          const identity = accountIdentity(account)
          return {value: account.id, label: name === identity ? name : name + ' · ' + identity}
        })
        if (!offset) options.unshift({value: '', label: '全部账号'})
        return {options, total: options.length, nextOffset: nextCursor ? offset + 1 : undefined}
      }} />
  </div>
}

type HistoryProps = {admin?: boolean; accountId?: string; code?: string; version?: number; view: 'orders' | 'balance' | 'redemptions'; actions?: ReactNode}

export function BillingHistory({admin = false, accountId = '', code = '', version, view, actions}: HistoryProps) {
  const {timezone} = usePreferences()
  const [filter, setFilter] = useState({accountId: '', kind: '', state: '', from: 0n, until: 0n, id: '', code: ''})
  const [detail, setDetail] = useState<BalanceEntry | BillingOrder>()
  const page = usePagination('')
  const balance = view === 'balance'
  const redemptions = view === 'redemptions' || !!code
  const showAccount = admin && !accountId
  const query = {admin, accountId: accountId || filter.accountId, kind: view === 'redemptions' ? 'redeem' : filter.kind}
  const panel = usePanel(async signal => {
    if (balance) {
      const {entries, nextCursor} = await api.listBalanceEntries({
        ...query, from: filter.from, until: filter.until, cursor: page.cursor,
      }, {signal})
      return {entries, nextCursor}
    }
    const {orders, nextBefore} = await api.listBillingOrders({
      ...query, excludeRedemptions: !admin && view === 'orders', code: code || filter.code,
      state: code ? 'succeeded' : filter.state, id: filter.id, before: BigInt(page.cursor),
    }, {signal})
    return {orders, nextCursor: nextBefore ? String(nextBefore) : ''}
  }, JSON.stringify([query, view, code, filter.code, filter.id, filter.state, String(filter.from), String(filter.until), page.cursor, version]))
  const {refresh} = panel
  useEffect(() => {
    const reload = () => void refresh(true)
    window.addEventListener('billing-changed', reload)
    window.addEventListener('focus', reload)
    return () => {
      window.removeEventListener('billing-changed', reload)
      window.removeEventListener('focus', reload)
    }
  }, [refresh])

  const accountColumn = showAccount ? ['账号'] : []
  return <div className="billing-history" onKeyDown={event => {
    if ((code || accountId) && detail && event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      setDetail(undefined)
    }
  }}>
    {!redemptions && <Filters variant="workspace" actions={actions} advanced={balance
      ? <TimeRange from={filter.from} until={filter.until} />
      : <><label>订单号<input type="search" name="id" /></label>
        {admin && <label>兑换码<input name="code" /></label>}</>}
      apply={data => {
        setFilter({
          accountId: field(data, 'accountId'), kind: field(data, 'kind'), state: field(data, 'state'),
          from: timeValue(data, 'from', timezone, filter.from), until: timeValue(data, 'until', timezone, filter.until),
          id: field(data, 'id'), code: field(data, 'code'),
        })
        page.reset()
      }}>
      {showAccount && <AccountFilter />}
      <label>类型<select name="kind"><Options labels={balance ? balanceKindLabels : admin ? orderKindLabels : purchaseKindLabels} /></select></label>
      {!balance && <label>状态<select name="state"><Options labels={orderStateLabels} /></select></label>}
    </Filters>}
    <PanelStatus {...panel} />
    {panel.data?.entries && <DataTable variant="workspace" label="余额流水"
      columns={['类型', ...accountColumn, '变动金额', '变动后余额', '时间', '操作']}
      rows={panel.data.entries.map((entry, index) => ({
        id: [entry.accountId, entry.reference, index].join('-'),
        cells: [
          <><strong>{balanceKindLabels[entry.kind] || entry.kind}</strong>{entry.modelAlias && <small>{entry.modelAlias}</small>}
            {toolKindLabels[entry.kind] && <small>{toolQuantityLabel(entry.kind, entry.quantity)}</small>}</>,
          ...(showAccount ? [entry.accountId] : []),
          <span className="billing-movement" data-credit={!entry.delta.startsWith('-')}>
            {entry.delta.startsWith('-') ? '' : '+'}{billingAmountLabel(entry.delta, entry.currency)}
          </span>,
          billingAmountLabel(entry.balanceAfter, entry.currency), formatAccountTime(entry.createdAt, timezone, shortDateTime),
          <button type="button" className="workspace-row-detail" onClick={() => setDetail(entry)}>详情</button>,
        ],
      }))} />}
    {panel.data?.orders && <DataTable variant="workspace" label={redemptions ? '兑换记录' : '订单列表'}
      columns={[...(view === 'redemptions' ? ['兑换码'] : []), redemptions ? '兑换内容' : '订单', ...accountColumn, ...(redemptions ? [] : ['应付', '状态']), '时间', '操作']}
      rows={panel.data.orders.map(order => ({
        id: order.id, cells: [
          ...(view === 'redemptions' ? [order.code] : []),
          <><strong>{order.tierName || (redemptions ? '余额' : orderKindLabels[order.kind])}</strong>
            <small>{order.tierName && !redemptions && orderKindLabels[order.kind] + ' · '}
              {order.tierName ? termLabel(order.duration) : billingAmountLabel(order.amount, order.currency)}</small></>,
          ...(showAccount ? [order.accountId] : []),
          ...(redemptions ? [] : [order.kind === 'redeem' ? '—' : billingAmountLabel(order.due, order.currency),
            <><OrderState order={order} />{order.refundState && <small>{refundStateLabels[order.refundState]}</small>}</>]),
          formatAccountTime(order.createdAt, timezone, shortDateTime),
          <button type="button" className="workspace-row-detail" onClick={() => setDetail(order)}>详情</button>,
        ],
      }))} />}
    <Pager variant="workspace" previous={page.previous}
      next={panel.data?.nextCursor ? () => page.next(panel.data!.nextCursor) : undefined} />
    {detail && <Dialog title={'delta' in detail ? '流水详情' : '订单详情'} close={() => setDetail(undefined)} className="admin-detail">
      {'delta' in detail ? <dl className="log-fields">
        <dt>类型</dt><dd>{balanceKindLabels[detail.kind]}</dd>
        {admin && <><dt>账号 ID</dt><dd>{detail.accountId}</dd></>}
        <dt>变动金额</dt><dd>{billingAmountLabel(detail.delta, detail.currency)}</dd>
        <dt>变动后余额</dt><dd>{billingAmountLabel(detail.balanceAfter, detail.currency)}</dd>
        {detail.modelAlias && <><dt>模型</dt><dd>{detail.modelAlias}</dd></>}
        {toolKindLabels[detail.kind] && <><dt>计费用量</dt><dd>{toolQuantityLabel(detail.kind, detail.quantity)}</dd></>}
        {detail.reference && <><dt>关联记录</dt><dd>{detail.reference}</dd></>}
        <dt>时间</dt><dd>{formatAccountTime(detail.createdAt, timezone)}</dd>
      </dl> : <OrderDetail order={detail} admin={admin} close={() => setDetail(undefined)} />}
    </Dialog>}
  </div>
}

function OrderState({order}: {order: BillingOrder}) {
  const state = order.state
  return <StatusLabel tone={state === 'succeeded' ? 'success' : state === 'failed' ? 'danger' : state === 'pending' ? 'warning' : 'neutral'}>
    {orderStateLabels[state] ?? state}
  </StatusLabel>
}

function OrderDetail({order, admin, close}: {order: BillingOrder; admin: boolean; close: () => void}) {
  const {timezone} = usePreferences()
  const money = (value: string) => billingAmountLabel(value, order.currency)
  return <>
    <dl className="log-fields">
      <dt>订单号</dt><dd>{order.id}</dd>
      {admin && <><dt>账号 ID</dt><dd>{order.accountId}</dd></>}
      <dt>类型</dt><dd>{order.automatic && '自动'}{orderKindLabels[order.kind]}</dd>
      <dt>状态</dt><dd><OrderState order={order} /></dd>
      {order.tierName && <>
        <dt>{operationLabels[order.operation] || '订阅档位'}</dt><dd>{order.tierName} · {termLabel(order.duration)}</dd>
      </>}
      {order.code && <><dt>兑换码</dt><dd>{order.code}</dd></>}
      {order.kind !== 'redeem' && <>
        {order.tierId && <><dt>原价</dt><dd>{money(order.price)}</dd></>}
        {!!order.credit && order.credit !== '0' && <><dt>剩余价值抵扣</dt><dd>{money(order.credit)}</dd></>}
        <dt>应付金额</dt><dd>{money(order.due)}</dd>
      </>}
      {!order.tierId && <><dt>到账金额</dt><dd>{money(order.amount)}</dd></>}
      {order.provider && <><dt>支付方式</dt><dd>{order.provider === 'debug' ? '调试支付' : order.provider}</dd></>}
      {order.refundState && <>
        <dt>退款</dt><dd>{money(order.refund)} · {refundStateLabels[order.refundState]}</dd>
        {order.refunds.map(refund => <Fragment key={refund.paymentId}>
          <dt>原支付单</dt><dd>{refund.paymentId}<br />{money(refund.amount)} · {refundStateLabels[refund.state] || refund.state}</dd>
        </Fragment>)}
      </>}
      <dt>创建时间</dt><dd>{formatAccountTime(order.createdAt, timezone)}</dd>
      {(order.state === 'pending' || order.state === 'processing') && order.expiresAt > 0n && <><dt>支付截止</dt><dd>{formatAccountTime(order.expiresAt, timezone)}</dd></>}
      {order.state === 'succeeded' && order.startsAt > 0n && <>
        <dt>生效时间</dt><dd>{formatAccountTime(order.startsAt, timezone)}</dd>
        <dt>到期时间</dt><dd>{subscriptionEndLabel(order.endsAt, timezone)}</dd>
      </>}
    </dl>
    {!admin && ['pending', 'processing', 'failed', 'expired'].includes(order.state) && <div className="dialog-actions billing-pay-action">
      <button type="button" className="primary" onClick={() => {
        close()
        window.dispatchEvent(new CustomEvent('billing-pay', {detail: order}))
      }}>{order.state === 'failed' || order.state === 'expired' ? '重新结算' : '继续支付'}</button>
    </div>}
  </>
}
