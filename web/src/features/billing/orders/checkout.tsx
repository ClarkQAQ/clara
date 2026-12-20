import { Check, CircleCheck, CreditCard, FlaskConical, LockKeyhole } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { api } from '../../../shared/api/api'
import { billingAmountPattern } from '../../admin/system/admin-settings-values'
import { billingAmountLabel, subscriptionEndLabel, topupSavings } from '../billing-display'
import { orderStateLabels, paymentLabel, refundStateLabels, vibePay } from './order-labels'
import { Dialog } from '../../../shared/ui/dialog'
import { DisplayError, errorMessage, errorReason, reasonMessage } from '../../../shared/errors/errors'
import { usePreferences } from '../../../shared/preferences/preferences-context'
import type { BillingCatalog, BillingOrder, BillingPaymentMethod, BillingPreferences, BillingPurchase } from '../../../rpc/cloud/v1/billing_pb'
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
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [quoting, setQuoting] = useState(false)
  const request = useRef<AbortController | null>(null)
  const [version, setVersion] = useState(0)
  const redeem = 'redeem' in input
  const topup = 'topup' in input
  const recharge = topup || 'order' in input && input.order.kind === 'recharge'
  const current = order ?? quote?.order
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
    setError('')
    setQuoting(true)
    try {
      const result = await api.previewBillingOrder({purchase}, {signal: controller.signal})
      if (!result.quote) throw new DisplayError('订单信息不可用')
      if (!controller.signal.aborted) setQuote({order: result.quote, token: result.token, key: crypto.randomUUID(), purchase, methods: result.methods})
    } catch (reason) {
      if (!controller.signal.aborted) setError(errorMessage(reason))
    } finally {
      if (!controller.signal.aborted) setQuoting(false)
    }
  }
  useEffect(() => {
    setQuote(undefined)
    setError('')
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
    if (!quote) throw new DisplayError('请重新结算')
    return api.createBillingOrder({
      purchase: quote.purchase, token: quote.token, idempotencyKey: quote.key,
      provider: needsPayment ? selected?.provider : '',
    })
  }

  async function confirm(result?: string) {
    if (busy || (!order && !quote)) return
    setError('')
    setBusy(true)
    try {
      const next = await submit(result)
      if (!next.order) throw new DisplayError('未收到订单状态')
      setOrder(next.order)
      window.dispatchEvent(new Event('billing-changed'))
      if ('redirectUrl' in next && next.redirectUrl) window.location.assign(next.redirectUrl)
    } catch (reason) {
      setError(errorMessage(reason))
      if (['billing_quote_changed', 'payment_unavailable', 'redemption_limit', 'redemption_expired', 'redemption_invalid'].includes(errorReason(reason) ?? '')) {
        setQuote(undefined)
      }
    } finally {setBusy(false)}
  }
  const title = paid ? '交易完成' : pending && debug ? '模拟支付' : order ? orderStateLabels[order.state] : redeem ? '兑换码' : '结算'
  return <Dialog title={title} className="checkout-screen" close={close} closeDisabled={busy} hideTitle>
    <div className="checkout-column">
      <h2>{paid && <CircleCheck />}{title}</h2>
      {!order && topup && <section>
        <h3>充值金额</h3>
        <div className="topup-options">
          {catalog.topups.map(pack => {
            const savings = topupSavings(pack.price, pack.amount)
            return <button type="button" key={pack.id} aria-pressed={pack.id === topupId}
              disabled={busy} onClick={() => {setTopupId(pack.id); setAmount('')}}>
              <strong>{money(pack.price)}</strong>
              {pack.price !== pack.amount && <span>到账 {money(pack.amount)}</span>}
              {savings && <small>{savings}</small>}
              {pack.id === topupId && <Check />}
            </button>
          })}
          <input aria-label="自定义充值金额" inputMode="decimal" disabled={busy} placeholder={'其他金额（' + currency + '）'} value={amount}
            onFocus={() => setTopupId('')} onChange={event => {setAmount(event.currentTarget.value.trim()); setTopupId('')}} />
        </div>
        {amount && !custom && <p role="alert" className="danger">请输入大于零的金额，最多 14 位小数</p>}
      </section>}
      {!order && redeem && <form className="redeem-form" onSubmit={event => {
        event.preventDefault()
        if (code.trim() && !quoting) void preview({code:code.trim()})
      }}>
        <input aria-label="兑换码" placeholder="输入兑换码" autoComplete="off" disabled={busy} value={code} onChange={event => {
          request.current?.abort()
          setCode(event.currentTarget.value)
          setQuote(undefined)
          setQuoting(false)
          setError('')
        }} required />
        <button className="chip" disabled={!code.trim() || quoting || busy}>查看</button>
      </form>}
      {quoting && <p role="status">正在计算…</p>}
      {current && <>
        {needsPayment && !order && <section>
          <h3>付款方式</h3>
          {!methods.length && <p className="subtle">暂无可用支付方式</p>}
          {methods.map(method => <button type="button" key={method.provider} className="payment-method"
            aria-pressed={selected === method} disabled={busy || !!method.unavailableReason} onClick={() => choose(method.provider)}>
            {method.provider === 'debug' ? <FlaskConical /> : <CreditCard />}
            <span>{paymentLabel(method.provider, method.sandbox)}
              {method.unavailableReason && <small>{reasonMessage(method.unavailableReason)}</small>}
            </span>
            {selected === method && <Check />}
          </button>)}
          {selected?.sandbox && <p className="subtle">沙箱支付会增加余额或发放套餐权益。</p>}
        </section>}
        <section>
          <h3>订单摘要</h3>
          <dl className="checkout-summary">
            {order?.provider && <><dt>付款方式</dt><dd>{paymentLabel(order.provider, order.sandbox)}</dd></>}
            {current.tierName && <>
              <dt>{current.operation === 'change' ? '更换套餐' : current.operation === 'renew' ? '续费' : '开通订阅'}</dt>
              <dd>{current.tierName} · {termLabel(current.duration)}</dd>
              {(!order || paid) && <><dt>到期时间</dt><dd>{subscriptionEndLabel(current.endsAt, timezone)}</dd></>}
            </>}
            {current.amount && (!order || paid) && <><dt>到账余额</dt><dd>{money(current.amount)}</dd></>}
            {current.kind !== 'redeem' && <><dt>{topup || current.amount ? '充值价格' : '套餐价格'}</dt><dd>{money(current.price)}</dd></>}
            {current.credit !== '0' && <><dt>原套餐剩余价值抵扣</dt><dd>−{money(current.credit)}</dd></>}
            {current.refund !== '0' && <><dt>{refundStateLabels[current.refundState] ?? '预计退款'}</dt><dd>{money(current.refund)}</dd></>}
            {current.kind !== 'redeem' && <>
              <dt className="checkout-total">{paid || current.paidAt > 0n ? '实付金额' : '应付金额'}</dt>
              <dd className="checkout-total">{money(current.due)}</dd>
            </>}
          </dl>
          {!order && current.operation === 'change' && <p className="subtle">换档后原套餐立即结束，剩余额度失效。</p>}
          {current.refund !== '0' && !order && <p className="subtle">整分原路退回，不足一分或原路退款失败的部分转入余额。</p>}
        </section>
      </>}
      {error && <p className="danger" role="alert">{error}</p>}
      {pending && order.provider === vibePay ? <div className="payment-actions">
        {order.cancelRequested ? <p role="status">正在确认取消结果</p> :
          <button className="primary" disabled={busy} onClick={() => void confirm('continue')}>继续支付</button>}
        <button className="chip" disabled={busy} onClick={() => void confirm('refresh')}>刷新状态</button>
        {!order.cancelRequested && <button className="chip" disabled={busy} onClick={() => void confirm('cancel')}>取消支付</button>}
      </div> : pending && !debug ? <p className="subtle">暂无可用支付方式</p> : pending ? <div className="payment-actions">
        {order.state === 'processing' && <p role="status">支付处理中</p>}
        <button className="primary" disabled={busy} onClick={() => void confirm('succeeded')}>模拟支付成功</button>
        <button className="chip" disabled={busy} onClick={() => void confirm('failed')}>模拟失败</button>
        {order.state === 'pending' && <button className="chip" disabled={busy} onClick={() => void confirm('processing')}>模拟处理中</button>}
        <button className="chip" disabled={busy} onClick={() => void confirm('canceled')}>取消支付</button>
      </div> : order ? <>
        {order.refundState === 'pending' && <button className="chip" disabled={busy} onClick={() => void confirm('refresh')}>刷新退款状态</button>}
        {order.refundState !== 'pending' && ['failed', 'expired'].includes(order.state) && <button className="primary" onClick={() => setOrder(undefined)}>重新结算</button>}
        <button className={paid ? 'primary' : 'chip'} onClick={close}>完成</button>
      </> : quote && needsPayment && !selected ? <button className="chip" disabled={busy} onClick={() => setVersion(n => n + 1)}>刷新报价</button>
        : quote ? <button className="primary" disabled={busy} onClick={() => void confirm()}>
        <LockKeyhole />{busy ? '正在提交…' : redeem ? '确认兑换' : recharge ? '确认充值' : '确认购买'}
      </button> : error && !redeem && <button className="chip" onClick={() => setVersion(n => n + 1)}>重新结算</button>}
    </div>
  </Dialog>
}
