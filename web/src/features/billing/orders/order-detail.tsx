import { Fragment, useState } from 'react'
import { api } from '../../../shared/api/api'
import { errorMessage } from '../../../shared/errors/errors'
import type { BillingOrder } from '../../../rpc/cloud/v1/billing_pb'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { StatusLabel } from '../../../shared/ui/forms/settings-components'
import { billingAmountLabel, subscriptionEndLabel } from '../billing-display'
import { operationLabels, orderKindLabels, orderStateLabels, paymentLabel, refundStateLabels, vibePay } from './order-labels'
import { termLabel } from '../subscription-card'

export function OrderState({order}: {order: BillingOrder}) {
  const state = order.state
  return <StatusLabel tone={state === 'succeeded' ? 'success' : state === 'failed' ? 'danger' : state === 'pending' ? 'warning' : 'neutral'}>
    {order.cancelRequested && state === 'pending' ? '取消确认中' : orderStateLabels[state] ?? state}
  </StatusLabel>
}

export function OrderDetail({order: initial, admin, close, initialError}: {
  order: BillingOrder; admin: boolean; close: () => void; initialError: string
}) {
  const [order, setOrder] = useState(initial)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(initialError)
  const pending = ['pending', 'processing'].includes(order.state)
  const retry = ['failed', 'expired'].includes(order.state) && order.refundState !== 'pending'
  const refreshable = order.refundState === 'pending' || (pending && order.provider === vibePay)
  async function manage(action: string) {
    setBusy(true)
    setError('')
    try {
      if (admin) {
        const {orders} = await api.listBillingOrders({id: order.id, admin})
        if (orders[0]) setOrder(orders[0])
      } else {
        const result = await api.manageBillingPayment({id: order.id, action})
        if (result.order) setOrder(result.order)
        if (result.redirectUrl) window.location.assign(result.redirectUrl)
      }
      window.dispatchEvent(new Event('billing-changed'))
    } catch (reason) {
      setError(errorMessage(reason))
    } finally {setBusy(false)}
  }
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
        <dt>{order.paidAt > 0n ? '实付金额' : '应付金额'}</dt><dd>{money(order.due)}</dd>
      </>}
      {!order.tierId && order.state === 'succeeded' && <><dt>到账金额</dt><dd>{money(order.amount)}</dd></>}
      {order.provider && <><dt>支付方式</dt><dd>{paymentLabel(order.provider, order.sandbox)}</dd></>}
      {admin && order.paymentApplicationId && <><dt>收款应用</dt><dd>{order.paymentApplicationName}<br />{order.paymentApplicationId}</dd></>}
      {admin && order.transactionId && <><dt>支付宝交易号</dt><dd>{order.transactionId}</dd></>}
      {order.paidAt > 0n && <><dt>付款时间</dt><dd>{formatAccountTime(order.paidAt, timezone)}</dd></>}
      {order.refundState && <>
        <dt>退款</dt><dd>{money(order.refund)} · {refundStateLabels[order.refundState]}</dd>
        {order.refunds.map(refund => <Fragment key={refund.paymentId}>
          <dt>原支付单</dt><dd>{refund.paymentId}</dd>
          {!refund.originalAmount && !refund.balanceAmount &&
            <><dt>{refundStateLabels[refund.state] ?? refund.state}</dt><dd>{money(refund.amount)}</dd></>}
          {refund.originalAmount && refund.originalAmount !== '0' && <><dt>{refund.state === 'pending' ? '原路退款中' : '已原路退回'}</dt><dd>{money(refund.originalAmount)}</dd></>}
          {refund.balanceAmount && refund.balanceAmount !== '0' && <><dt>已退至余额</dt><dd>{money(refund.balanceAmount)}</dd></>}
        </Fragment>)}
      </>}
      <dt>创建时间</dt><dd>{formatAccountTime(order.createdAt, timezone)}</dd>
      {(order.state === 'pending' || order.state === 'processing') && order.expiresAt > 0n && <><dt>支付截止</dt><dd>{formatAccountTime(order.expiresAt, timezone)}</dd></>}
      {order.state === 'succeeded' && order.startsAt > 0n && <>
        <dt>生效时间</dt><dd>{formatAccountTime(order.startsAt, timezone)}</dd>
        <dt>到期时间</dt><dd>{subscriptionEndLabel(order.endsAt, timezone)}</dd>
      </>}
    </dl>
    {error && <p className="error" role="alert">{error}</p>}
    {(refreshable || !admin && (pending || retry)) && <div className="dialog-actions billing-pay-action">
      {refreshable && <button type="button" className="chip" disabled={busy} onClick={() => void manage('refresh')}>刷新状态</button>}
      {!admin && pending && order.provider === vibePay && !order.cancelRequested && <>
        <button type="button" className="chip" disabled={busy} onClick={() => void manage('cancel')}>取消支付</button>
        <button type="button" className="primary" disabled={busy} onClick={() => void manage('continue')}>继续支付</button>
      </>}
      {!admin && (retry || pending && order.provider === 'debug') && <button type="button" className="primary" onClick={() => {
        close()
        window.dispatchEvent(new CustomEvent('billing-pay', {detail: order}))
      }}>{retry ? '重新结算' : '继续支付'}</button>}
    </div>}
  </>
}
