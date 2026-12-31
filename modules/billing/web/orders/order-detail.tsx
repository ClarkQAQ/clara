import { useOrderChange } from './use-order-change'
import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { quota } from '@clara/containers/web/model'
import { t } from '../../../../web/src/shared/i18n'
import { Fragment, useState } from 'react'
import { api } from '../../../../web/src/shared/api/api'
import type { BillingOrder } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { formatAccountTime } from '../../../../web/src/shared/lib/account-time'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import { StatusLabel } from '../../../../web/src/shared/ui/forms/settings-components'
import { billingAmountLabel, subscriptionEndLabel } from '../billing-display'
import { operationLabels, orderKindLabels, orderStateLabels, paymentLabel, refundStateLabels, vibePay } from './order-labels'
import { termLabel } from '../subscription-card'

export function OrderState({order}: {order: BillingOrder}) {
  const state = order.state
  return <StatusLabel tone={state === 'succeeded' ? 'success' : state === 'failed' ? 'danger' : state === 'pending' ? 'warning' : 'neutral'}>
    {order.cancelRequested && state === 'pending' ? t('billing.order.cancellation') : orderStateLabels[state] ?? state}
  </StatusLabel>
}

export function OrderDetail({order: initial, admin, close, initialError}: {
  order: BillingOrder; admin: boolean; close: () => void; initialError: unknown
}) {
  const [order, setOrder] = useState(initial)
  const [busy, setBusy] = useState(false)
  useOrderChange(order.id, admin, busy, setOrder)
  const [error, setError] = useErrorMessage(initialError)
  const pending = ['pending', 'processing'].includes(order.state)
  const retry = ['failed', 'expired'].includes(order.state) && order.refundState !== 'pending'
  const refreshable = order.refundState === 'pending' || (pending && order.provider === vibePay)
  async function manage(action: string) {
    setBusy(true)
    setError(undefined)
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
      setError(reason)
    } finally {setBusy(false)}
  }
  const {timezone} = usePreferences()
  const containers = quota(order.containersJson)
  const money = (value: string) => billingAmountLabel(value, order.currency)
  return <>
    <dl className="log-fields">
      <dt>{t('billing.order.number')}</dt><dd>{order.id}</dd>
      {admin && <><dt>{t('billing.accountId')}</dt><dd>{order.accountId}</dd></>}
      <dt>{t('billing.type')}</dt><dd>{order.automatic ? t('billing.order.automatic', {kind: orderKindLabels()[order.kind]}) : orderKindLabels()[order.kind]}</dd>
      <dt>{t('common.status')}</dt><dd><OrderState order={order} /></dd>
      {order.tierName && <>
        <dt>{operationLabels[order.operation] || t('billing.order.tier')}</dt><dd>{order.tierName} · {termLabel(order.duration)}</dd>
      </>}
      {containers && <><dt>{t('container.title')}</dt><dd>{containers}</dd></>}
      {order.code && <><dt>{t('billing.redemptionCode')}</dt><dd>{order.code}</dd></>}
      {order.kind !== 'redeem' && <>
        {order.tierId && <><dt>{t('billing.order.originalPrice')}</dt><dd>{money(order.price)}</dd></>}
        {!!order.credit && order.credit !== '0' && <><dt>{t('billing.order.credit')}</dt><dd>{money(order.credit)}</dd></>}
        <dt>{order.paidAt > 0n ? t('billing.checkout.paid') : t('billing.checkout.due')}</dt><dd>{money(order.due)}</dd>
      </>}
      {!order.tierId && order.state === 'succeeded' && <><dt>{t('billing.order.credited')}</dt><dd>{money(order.amount)}</dd></>}
      {order.provider && <><dt>{t('billing.order.method')}</dt><dd>{paymentLabel(order.provider, order.sandbox)}</dd></>}
      {admin && order.paymentApplicationId && <><dt>{t('billing.order.paymentApp')}</dt><dd>{order.paymentApplicationName}<br />{order.paymentApplicationId}</dd></>}
      {admin && order.transactionId && <><dt>{t('billing.order.alipayId')}</dt><dd>{order.transactionId}</dd></>}
      {order.paidAt > 0n && <><dt>{t('billing.order.paidAt')}</dt><dd>{formatAccountTime(order.paidAt, timezone)}</dd></>}
      {order.refundState && <>
        <dt>{t('billing.refund')}</dt><dd>{money(order.refund)} · {refundStateLabels[order.refundState]}</dd>
        {order.refunds.map(refund => <Fragment key={refund.paymentId}>
          <dt>{t('billing.order.original')}</dt><dd>{refund.paymentId}</dd>
          {!refund.originalAmount && !refund.balanceAmount &&
            <><dt>{refundStateLabels[refund.state] ?? refund.state}</dt><dd>{money(refund.amount)}</dd></>}
          {refund.originalAmount && refund.originalAmount !== '0' && <><dt>{refund.state === 'pending' ? t('billing.order.refunding') : t('billing.order.refunded')}</dt><dd>{money(refund.originalAmount)}</dd></>}
          {refund.balanceAmount && refund.balanceAmount !== '0' && <><dt>{t('billing.order.refundedBalance')}</dt><dd>{money(refund.balanceAmount)}</dd></>}
        </Fragment>)}
      </>}
      <dt>{t('billing.order.created')}</dt><dd>{formatAccountTime(order.createdAt, timezone)}</dd>
      {(order.state === 'pending' || order.state === 'processing') && order.expiresAt > 0n && <><dt>{t('billing.order.deadline')}</dt><dd>{formatAccountTime(order.expiresAt, timezone)}</dd></>}
      {order.state === 'succeeded' && order.startsAt > 0n && <>
        <dt>{t('billing.plan.starts')}</dt><dd>{formatAccountTime(order.startsAt, timezone)}</dd>
        <dt>{t('billing.plan.expires')}</dt><dd>{subscriptionEndLabel(order.endsAt, timezone)}</dd>
      </>}
    </dl>
    {error && <p className="error" role="alert">{error}</p>}
    {(refreshable || !admin && (pending || retry)) && <div className="dialog-actions billing-pay-action">
      {refreshable && <button type="button" className="chip" disabled={busy} onClick={() => void manage('refresh')}>{t('billing.checkout.refresh')}</button>}
      {!admin && pending && order.provider === vibePay && !order.cancelRequested && <>
        <button type="button" className="chip" disabled={busy} onClick={() => void manage('cancel')}>{t('billing.checkout.cancel')}</button>
        <button type="button" className="primary" disabled={busy} onClick={() => void manage('continue')}>{t('billing.checkout.continue')}</button>
      </>}
      {!admin && (retry || pending && order.provider === 'debug') && <button type="button" className="primary" onClick={() => {
        close()
        window.dispatchEvent(new CustomEvent('billing-pay', {detail: order}))
      }}>{retry ? t('billing.checkout.restart') : t('billing.checkout.continue')}</button>}
    </div>}
  </>
}
