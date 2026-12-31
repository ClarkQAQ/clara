import { useOrderChange } from './use-order-change'
import { useErrorMessage } from '../../../../web/src/shared/errors/use-error-message'
import { quota } from '@clara/containers/web/model'
import { t } from '../../../../web/src/shared/i18n'
import { Check, CircleCheck, CreditCard, FlaskConical, LockKeyhole } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { api } from '../../../../web/src/shared/api/api'
import { billingAmountPattern } from '@clara/admin/web/system/admin-settings-values'
import { billingAmountLabel, subscriptionEndLabel, topupSavings } from '../billing-display'
import { orderStateLabels, paymentLabel, refundStateLabels, vibePay } from './order-labels'
import { Dialog } from '../../../../web/src/shared/ui/dialog'
import { DisplayError, errorReason, reasonMessage } from '../../../../web/src/shared/errors/errors'
import { usePreferences } from '../../../../web/src/shared/preferences/preferences-context'
import type { BillingCatalog, BillingOrder, BillingPaymentMethod, BillingPreferences, BillingPurchase } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { termLabel } from '../subscription-card'

export type CheckoutInput = {order: BillingOrder} | {tierId: string; offerId: string} | {redeem: true} | {topup: true}
type Purchase = Partial<Omit<BillingPurchase, '$typeName' | '$unknown'>>
type Preview = {order: BillingOrder; token: string; purchase: Purchase; key: string; methods: BillingPaymentMethod[]}

function retryInput(order: BillingOrder): Purchase {
  if (order.tierId) return {tierId:order.tierId, offerId:order.offerId}
  return order.topupId ? {topupId:order.topupId} : {amount:order.price}
}

export function Checkout({input, catalog, preferences, close}: {
  input: CheckoutInput; catalog: BillingCatalog; preferences: BillingPreferences; close: () => void
}) {
  const {timezone} = usePreferences()
  const currency = catalog.currency
  const [choice, choose] = useState('')
  const [order, setOrder] = useState('order' in input && ['pending', 'processing'].includes(input.order.state) ? input.order : undefined)
  const [quote, setQuote] = useState<Preview>()
  const methods = quote?.methods ?? []
  const available = methods.filter(method => !method.unavailableReason)
  const selected = available.find(method => method.provider === choice) ?? available[0]
  const debug = order?.provider === 'debug' && preferences.providers.includes('debug')
  const [amount, setAmount] = useState('')
  const [code, setCode] = useState('')
  const [topupId, setTopupId] = useState(catalog.topups[0]?.id || '')
  const [error, setError] = useErrorMessage()
  const [busy, setBusy] = useState(false)
  useOrderChange(order?.id, false, busy, setOrder)
  const [quoting, setQuoting] = useState(false)
  const request = useRef<AbortController | null>(null)
  const [version, setVersion] = useState(0)
  const redeem = 'redeem' in input
  const topup = 'topup' in input
  const recharge = topup || 'order' in input && input.order.kind === 'recharge'
  const current = order ?? quote?.order
  const containers = quota(current?.containersJson)
  const money = (value: string) => billingAmountLabel(value, currency)
  const paid = order?.state === 'succeeded'
  const pending = order && ['pending', 'processing'].includes(order.state)
  const needsPayment = current && current.due !== '0'
  const custom = !topupId && new RegExp('^' + billingAmountPattern + '$').test(amount) && /[1-9]/.test(amount)

  async function preview(purchase: Purchase) {
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    setQuote(undefined)
    setError(undefined)
    setQuoting(true)
    try {
      const result = await api.previewBillingOrder({purchase}, {signal: controller.signal})
      if (!result.quote) throw new DisplayError(() => t('billing.checkout.orderUnavailable'))
      if (!controller.signal.aborted) setQuote({order: result.quote, token: result.token, key: crypto.randomUUID(), purchase, methods: result.methods})
    } catch (reason) {
      if (!controller.signal.aborted) setError(reason)
    } finally {
      if (!controller.signal.aborted) setQuoting(false)
    }
  }
  useEffect(() => {
    setQuote(undefined)
    setError(undefined)
    setQuoting(false)
    if (order || redeem) return
    if (topup && !topupId && !custom) return
    const purchase = 'tierId' in input ? input : 'order' in input ? retryInput(input.order) :
      topupId ? {topupId} : {amount}
    const timeout = setTimeout(() => void preview(purchase), topup && !topupId ? 240 : 0)
    return () => {clearTimeout(timeout); request.current?.abort()}
  }, [order, input, amount, topupId, custom, version])
  useEffect(() => () => request.current?.abort(), [])

  async function submit(result?: string) {
    if (order && result) {
      if (debug && result !== 'refresh') return api.resolveDebugPayment({id: order.id, result})
      return api.manageBillingPayment({id: order.id, action: result})
    }
    if (!quote) throw new DisplayError(() => t('billing.checkout.retry'))
    return api.createBillingOrder({
      purchase: quote.purchase, token: quote.token, idempotencyKey: quote.key,
      provider: needsPayment ? selected?.provider : '',
    })
  }

  async function confirm(result?: string) {
    if (busy || (!order && !quote)) return
    setError(undefined)
    setBusy(true)
    try {
      const next = await submit(result)
      if (!next.order) throw new DisplayError(() => t('billing.checkout.noStatus'))
      setOrder(next.order)
      window.dispatchEvent(new Event('billing-changed'))
      if ('redirectUrl' in next && next.redirectUrl) window.location.assign(next.redirectUrl)
    } catch (reason) {
      setError(reason)
      if (['billing_quote_changed', 'payment_unavailable', 'redemption_limit', 'redemption_expired', 'redemption_invalid'].includes(errorReason(reason) ?? '')) {
        setQuote(undefined)
      }
    } finally {setBusy(false)}
  }
  const title = paid ? t('billing.checkout.complete') : pending && debug ? t('billing.checkout.test') : order ? orderStateLabels[order.state] : redeem ? t('billing.redemptionCode') : t('billing.checkout')
  return <Dialog title={title} className="checkout-screen" close={close} closeDisabled={busy} hideTitle>
    <div className="checkout-column">
      <h2>{paid && <CircleCheck />}{title}</h2>
      {!order && topup && <section>
        <h3>{t('billing.checkout.amount')}</h3>
        <div className="topup-options">
          {catalog.topups.map(pack => {
            const savings = topupSavings(pack.price, pack.amount)
            return <button type="button" key={pack.id} aria-pressed={pack.id === topupId}
              disabled={busy} onClick={() => {setTopupId(pack.id); setAmount('')}}>
              <strong>{money(pack.price)}</strong>
              {pack.price !== pack.amount && <span>{t('billing.checkout.credit', {amount: money(pack.amount)})}</span>}
              {savings && <small>{savings}</small>}
              {pack.id === topupId && <Check />}
            </button>
          })}
          <input aria-label={t('billing.checkout.custom')} inputMode="decimal" disabled={busy} placeholder={t('billing.checkout.other', {currency})} value={amount}
            onFocus={() => setTopupId('')} onChange={event => {setAmount(event.currentTarget.value.trim()); setTopupId('')}} />
        </div>
        {amount && !custom && <p role="alert" className="danger">{t('billing.checkout.invalidAmount')}</p>}
      </section>}
      {!order && redeem && <form className="redeem-form" onSubmit={event => {
        event.preventDefault()
        if (code.trim() && !quoting) void preview({code:code.trim()})
      }}>
        <input aria-label={t('billing.redemptionCode')} placeholder={t('billing.checkout.code')} autoComplete="off" disabled={busy} value={code} onChange={event => {
          request.current?.abort()
          setCode(event.currentTarget.value)
          setQuote(undefined)
          setQuoting(false)
          setError(undefined)
        }} required />
        <button className="chip" disabled={!code.trim() || quoting || busy}>{t('billing.checkout.view')}</button>
      </form>}
      {quoting && <p role="status">{t('billing.checkout.calculating')}</p>}
      {current && <>
        {needsPayment && !order && <section>
          <h3>{t('billing.checkout.payment')}</h3>
          {!methods.length && <p className="subtle">{t('billing.auto.unavailable')}</p>}
          {methods.map(method => <button type="button" key={method.provider} className="payment-method"
            aria-pressed={selected === method} disabled={busy || !!method.unavailableReason} onClick={() => choose(method.provider)}>
            {method.provider === 'debug' ? <FlaskConical /> : <CreditCard />}
            <span>{paymentLabel(method.provider, method.sandbox)}
              {method.unavailableReason && <small>{reasonMessage(method.unavailableReason)}</small>}
            </span>
            {selected === method && <Check />}
          </button>)}
          {selected?.sandbox && <p className="subtle">{t('billing.checkout.sandbox')}</p>}
        </section>}
        <section>
          <h3>{t('billing.checkout.summary')}</h3>
          <dl className="checkout-summary">
            {order?.provider && <><dt>{t('billing.checkout.payment')}</dt><dd>{paymentLabel(order.provider, order.sandbox)}</dd></>}
            {current.tierName && <>
              <dt>{current.operation === 'change' ? t('billing.plan.change') : current.operation === 'renew' ? t('billing.plan.renew') : t('billing.plan.subscribe')}</dt>
              <dd>{current.tierName} · {termLabel(current.duration)}</dd>
              {(!order || paid) && <><dt>{t('billing.plan.expires')}</dt><dd>{subscriptionEndLabel(current.endsAt, timezone)}</dd></>}
            </>}
            {containers && <><dt>{t('container.title')}</dt><dd>{containers}</dd></>}
            {current.amount && (!order || paid) && <><dt>{t('billing.checkout.credited')}</dt><dd>{money(current.amount)}</dd></>}
            {current.kind !== 'redeem' && <><dt>{topup || current.amount ? t('billing.checkout.price') : t('billing.plan.price')}</dt><dd>{money(current.price)}</dd></>}
            {current.credit !== '0' && <><dt>{t('billing.checkout.previousCredit')}</dt><dd>−{money(current.credit)}</dd></>}
            {current.refund !== '0' && <><dt>{refundStateLabels[current.refundState] ?? t('billing.checkout.refund')}</dt><dd>{money(current.refund)}</dd></>}
            {current.kind !== 'redeem' && <>
              <dt className="checkout-total">{paid || current.paidAt > 0n ? t('billing.checkout.paid') : t('billing.checkout.due')}</dt>
              <dd className="checkout-total">{money(current.due)}</dd>
            </>}
          </dl>
          {!order && current.operation === 'change' && <p className="subtle">{t('billing.checkout.changeWarning')}</p>}
          {current.refund !== '0' && !order && <p className="subtle">{t('billing.checkout.refundPolicy')}</p>}
        </section>
      </>}
      {error && <p className="danger" role="alert">{error}</p>}
      {pending && order.provider === vibePay ? <div className="payment-actions">
        {order.cancelRequested ? <p role="status">{t('billing.checkout.canceling')}</p> :
          <button className="primary" disabled={busy} onClick={() => void confirm('continue')}>{t('billing.checkout.continue')}</button>}
        <button className="chip" disabled={busy} onClick={() => void confirm('refresh')}>{t('billing.checkout.refresh')}</button>
        {!order.cancelRequested && <button className="chip" disabled={busy} onClick={() => void confirm('cancel')}>{t('billing.checkout.cancel')}</button>}
      </div> : pending && !debug ? <p className="subtle">{t('billing.auto.unavailable')}</p> : pending ? <div className="payment-actions">
        {order.state === 'processing' && <p role="status">{t('billing.checkout.processing')}</p>}
        <button className="primary" disabled={busy} onClick={() => void confirm('succeeded')}>{t('billing.checkout.testSuccess')}</button>
        <button className="chip" disabled={busy} onClick={() => void confirm('failed')}>{t('billing.checkout.testFailure')}</button>
        {order.state === 'pending' && <button className="chip" disabled={busy} onClick={() => void confirm('processing')}>{t('billing.checkout.testPending')}</button>}
        <button className="chip" disabled={busy} onClick={() => void confirm('canceled')}>{t('billing.checkout.cancel')}</button>
      </div> : order ? <>
        {order.refundState === 'pending' && <button className="chip" disabled={busy} onClick={() => void confirm('refresh')}>{t('billing.checkout.refreshRefund')}</button>}
        {order.refundState !== 'pending' && ['failed', 'expired'].includes(order.state) && <button className="primary" onClick={() => setOrder(undefined)}>{t('billing.checkout.restart')}</button>}
        <button className={paid ? 'primary' : 'chip'} onClick={close}>{t('billing.checkout.done')}</button>
      </> : quote && needsPayment && !selected ? <button className="chip" disabled={busy} onClick={() => setVersion(n => n + 1)}>{t('billing.checkout.refreshQuote')}</button>
        : quote ? <button className="primary" disabled={busy} onClick={() => void confirm()}>
        <LockKeyhole />{busy ? t('billing.checkout.submitting') : redeem ? t('billing.checkout.confirmRedemption') : recharge ? t('billing.checkout.confirmTopup') : t('billing.checkout.confirmPurchase')}
      </button> : error && !redeem && <button className="chip" onClick={() => setVersion(n => n + 1)}>{t('billing.checkout.restart')}</button>}
    </div>
  </Dialog>
}
