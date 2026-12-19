import { Fragment } from 'react'
import type { BillingOrder } from '../../../rpc/cloud/v1/billing_pb'
import { formatAccountTime } from '../../../shared/lib/account-time'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import { StatusLabel } from '../../../shared/ui/forms/settings-components'
import { billingAmountLabel, subscriptionEndLabel } from '../billing-display'
import { operationLabels, orderKindLabels, orderStateLabels, refundStateLabels } from './order-labels'
import { termLabel } from '../subscription-card'

export function OrderState({order}: {order: BillingOrder}) {
  const state = order.state
  return <StatusLabel tone={state === 'succeeded' ? 'success' : state === 'failed' ? 'danger' : state === 'pending' ? 'warning' : 'neutral'}>
    {orderStateLabels[state] ?? state}
  </StatusLabel>
}

export function OrderDetail({order, admin, close}: {order: BillingOrder; admin: boolean; close: () => void}) {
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
