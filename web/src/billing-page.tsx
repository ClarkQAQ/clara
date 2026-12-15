import { toolLabels } from './tool-rights'
import { useEffect, useState } from 'react'
import { CirclePlus, Gift, Settings2 } from 'lucide-react'
import { api } from './api'
import { formatAccountTime } from './account-time'
import { UsageAnalysis } from './account-usage'
import { billingAmountLabel, billingBalanceLabel, billingUnits, effectivePlan, nextBillingUpdate, planLabel, subscriptionEndLabel } from './billing-display'
import { BillingHistory } from './billing-history'
import { Checkout, type CheckoutInput } from './checkout'
import { usePreferences } from './preferences'
import { usePanel, PanelStatus } from './panels'
import { Dialog } from './dialog'
import { billingAmountPattern } from './admin-settings-values'
import { errorMessage, DisplayError } from './errors'
import { Switch } from './form-controls'
import { PageHeading, type PageHeadingProps, SettingRow, SettingsGroup, SettingsTabPanels } from './settings-components'
import { subscriptionTabs, type SubscriptionTab } from './settings-route'
import { capacityLabel, SubscriptionCard, termLabel } from './subscription-card'
import type { BillingCatalog, BillingOrder, BillingPreferences, BillingOverview, BillingOffer } from './rpc/cloud/v1/billing_pb'
import './billing-page.css'

async function loadBilling(signal: AbortSignal) {
  const [{catalog}, {overview}, {preferences}] = await Promise.all([
    api.getBillingCatalog({}, {signal}), api.getMyBillingOverview({}, {signal}), api.getBillingPreferences({}, {signal}),
  ])
  if (!catalog || !overview || !preferences) throw new DisplayError('计费信息不可用')
  const sub = overview.subscription?.active ? overview.subscription : undefined
  const renewable = catalog.tiers.find(t => t.id === sub?.tierId)?.offers.filter(o => o.duration !== 'unlimited') ?? []
  return {catalog, overview, preferences, sub, renewable}
}

type BillingOptions = 'renew' | 'topup' | 'debug'

export default function BillingPage({section, select, heading}: {
  section: SubscriptionTab; select: (tab: SubscriptionTab) => void; heading: PageHeadingProps
}) {
  const {data, busy, error, refresh} = usePanel(loadBilling)
  const [checkout, setCheckout] = useState<CheckoutInput>()
  const [options, setOptions] = useState<BillingOptions>()
  useEffect(() => {
    const pay = (event: Event) => setCheckout({order: (event as CustomEvent<BillingOrder>).detail})
    const reload = () => void refresh(true)
    window.addEventListener('billing-pay', pay)
    window.addEventListener('billing-changed', reload)
    window.addEventListener('focus', reload)
    return () => {
      window.removeEventListener('billing-pay', pay)
      window.removeEventListener('billing-changed', reload)
      window.removeEventListener('focus', reload)
    }
  }, [refresh])
  useEffect(() => {
    if (!data) return
    const {overview, preferences} = data
    const sub = overview.subscription
    const next = nextBillingUpdate(overview)
    const topupDue = preferences.autoTopup && billingUnits(overview.balance) < billingUnits(preferences.threshold)
    const renewalDue = preferences.autoRenew && !sub?.active
    const checking = topupDue || renewalDue || preferences.topupStatus === 'processing' || preferences.renewalStatus === 'processing'
    const delay = Math.min(next - Date.now() + 150, checking && preferences.providers.length ? 6000 : Infinity)
    if (!Number.isFinite(delay)) return
    const timeout = setTimeout(() => window.dispatchEvent(new Event('billing-changed')), Math.min(2147483647, Math.max(1000, delay)))
    return () => clearTimeout(timeout)
  }, [data])
  return <>
    <PageHeading {...heading} actions={<>
      <button type="button" className="chip" disabled={!data} onClick={() => setCheckout({redeem: true})}><Gift />兑换码</button>
      <button type="button" className="primary" disabled={!data} onClick={() => setCheckout({topup: true})}><CirclePlus />充值</button>
    </>} />
    <SettingsTabPanels label={heading.title} tabs={subscriptionTabs} active={section} select={select}>
      <PanelStatus busy={busy && section !== 'usage'} error={error} refresh={refresh} />
      {section === 'usage' ? <UsageAnalysis /> : data && <BillingContent {...data} section={section} configure={setOptions} buy={setCheckout} />}
    </SettingsTabPanels>
    {data && checkout && <Checkout input={checkout} catalog={data.catalog} preferences={data.preferences} close={() => setCheckout(undefined)} />}
    {data && options && <AutomaticOptions mode={options} offers={data.renewable} currency={data.catalog.currency} preferences={data.preferences}
      close={() => setOptions(undefined)} />}
  </>
}

function BillingContent({section, overview, catalog, preferences, sub, renewable, configure, buy}: Awaited<ReturnType<typeof loadBilling>> & {
  section: Exclude<SubscriptionTab, 'usage'>
  configure: (mode: BillingOptions) => void; buy: (input: CheckoutInput) => void
}) {
  const debug = preferences.providers.includes('debug')
  const money = (value: string) => billingAmountLabel(value, catalog.currency)
  if (section === 'subscription') {
    const canRenew = debug && !!sub?.endsAt && renewable.length > 0
    return <>
      <CurrentPlan overview={overview} />
      {(canRenew || preferences.renewalStatus) &&
        <AutomaticRow name="自动续费" status={!debug && preferences.autoRenew ? 'paused' : preferences.renewalStatus} configure={() => configure('renew')}
          description={preferences.autoRenew ? '续费金额 ' + money(preferences.renewalPrice) : undefined} />}
      {catalog.tiers.length > 0 && <div className="storefront">
        <h2>选择套餐</h2>
        <div className="storefront-grid">
          {catalog.tiers.map(tier => tier.offers.length
            ? <PurchaseCard key={tier.id} tier={tier} currency={catalog.currency}
                active={sub?.tierId === tier.id} permanent={sub?.endsAt === 0n} buy={buy} />
            : <SubscriptionCard key={tier.id} tier={tier} currency={catalog.currency} current={effectivePlan(overview)?.tierId === tier.id} />)}
        </div>
      </div>}
    </>
  }
  return <>
    {section === 'balance' && <>
      <section className="wallet-summary" aria-label="当前余额">
        <span>当前余额</span>
        <strong title={billingAmountLabel(overview.balance, overview.currency)}>{billingBalanceLabel(overview.balance, overview.currency)}</strong>
      </section>
      {(debug || preferences.topupStatus) && <AutomaticRow name="自动充值" status={!debug && preferences.autoTopup ? 'paused' : preferences.topupStatus}
        description={preferences.autoTopup ? '余额低于 ' + money(preferences.threshold) + '，充值至 ' + money(preferences.target) : undefined}
        configure={() => configure('topup')} />}
      <h2>余额流水</h2>
    </>}
    <BillingHistory view={section} actions={section === 'orders' && debug &&
      <button type="button" className="chip" onClick={() => configure('debug')}><Settings2 />模拟支付设置</button>} />
  </>
}

function PurchaseCard({tier, currency, active, permanent, buy}: {
  tier: BillingCatalog['tiers'][number]; currency: string; active: boolean; permanent: boolean
  buy: (v: CheckoutInput) => void
}) {
  const [id, select] = useState('')
  const offer = tier.offers.find(o => o.id === id) ?? tier.offers[0]
  return <SubscriptionCard tier={tier} currency={currency} current={active} offerId={offer?.id} onOfferChange={select}>
    <button className={active ? 'chip' : 'primary'} disabled={active && permanent}
      onClick={() => buy({tierId: tier.id, offerId: offer.id})}>
      {active ? permanent ? '永久订阅' : '续费' : '选择 ' + tier.name}
    </button>
  </SubscriptionCard>
}

function CurrentPlan({overview}: {overview: BillingOverview}) {
  const {timezone} = usePreferences()
  const {subscription, balance, currency, rights} = overview
  const plan = effectivePlan(overview)
  const features = [
    rights && !rights.storageDisabled && capacityLabel(rights.storageBytes) + ' 存储空间',
    rights?.personalAgent && '个人 Agent 和自动化',
  ].filter(Boolean).join(' · ')
  return <div className="current-plan">
    <div>
      <strong>{planLabel(overview) || '未订阅'}</strong>
      {subscription && <>
        {!subscription.active && <p>{subscription.name} · 已结束</p>}
        <p>生效时间 {formatAccountTime(subscription.startsAt, timezone)}</p>
        <p>{subscription.endsAt ? '到期时间 ' : ''}{subscriptionEndLabel(subscription.endsAt, timezone)}</p>
      </>}
      {features && <p>{features}</p>}
      {toolLabels(rights) && <p>{toolLabels(rights)}</p>}
      {!!rights?.modelIds.length && <p>专属模型 · {rights.modelIds.join('、')}</p>}
    </div>
    <div>
      {plan?.unlimited && <span>不限使用额度</span>}
      {(!plan || plan.balanceOnly) && <span>按余额计费</span>}
      {plan?.windows.map((item, i) => <div key={i} className="usage-quota">
        <div className="usage-line"><span>{item.name}</span><span>剩余 {+item.remainingPercent.toFixed(1)}%</span></div>
        <progress value={item.remainingPercent} max={100} aria-label={item.name + '剩余额度'} />
        {item.resetsAt > 0n && <small className="subtle">{formatAccountTime(item.resetsAt, timezone)} 重置</small>}
      </div>)}
      <div className="usage-line current-plan-balance">
        <span>当前余额</span>
        <span title={billingAmountLabel(balance, currency)}>{billingBalanceLabel(balance, currency)}</span>
      </div>
    </div>
  </div>
}

const statusLabels: Record<string, string> = {enabled: '已开启', paused: '已暂停', failed: '扣款失败', expired: '订单已过期', processing: '处理中'}

function AutomaticRow({name, status, configure, description}: {name: string; status: string; configure: () => void; description?: string}) {
  return <SettingsGroup><SettingRow label={name} description={description}>
    <span>{statusLabels[status] ?? '已关闭'}</span>
    <button className="chip" onClick={configure}>管理</button>
  </SettingRow></SettingsGroup>
}

function AutomaticOptions({mode, offers, currency, preferences: p, close}: {
  mode: BillingOptions; offers: BillingOffer[]; currency: string; preferences: BillingPreferences; close: () => void
}) {
  const renew = mode === 'renew'
  const available = p.providers.includes('debug') && (!renew || offers.length > 0)
  const [enabled, toggle] = useState(renew ? p.autoRenew : p.autoTopup)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const title = renew ? '自动续费' : mode === 'topup' ? '自动充值' : '模拟支付设置'
  async function save(form: FormData) {
    const value = (key: string) => String(form.get(key) ?? '').trim()
    if (enabled && mode === 'topup' && billingUnits(value('target')) <= billingUnits(value('threshold'))) {
      setError('充值目标需高于余额阈值')
      return
    }
    setBusy(true)
    setError('')
    try {
      const change = renew ? {autoRenew: enabled, offerId: value('offer')} : mode === 'topup' ?
        {autoTopup: enabled, threshold: value('threshold'), target: value('target')} :
        {debugResult: value('result'), debugRefund: value('refund')}
      await api.updateBillingPreferences({section: mode, preferences: {...p, ...change}})
      window.dispatchEvent(new Event('billing-changed'))
      close()
    } catch (reason) {setError(errorMessage(reason))} finally {setBusy(false)}
  }
  return <Dialog title={title} close={close} closeDisabled={busy}>
    <form className="billing-options" onSubmit={event => {event.preventDefault(); void save(new FormData(event.currentTarget))}}>
      {mode === 'debug' ? <>
        <label>自动扣款结果<select name="result" defaultValue={p.debugResult}>
          <option value="succeeded">成功</option><option value="failed">失败</option><option value="processing">处理中</option>
        </select></label>
        <label>原路退款结果<select name="refund" defaultValue={p.debugRefund}>
          <option value="succeeded">成功</option><option value="failed">失败，退至余额</option><option value="pending">处理中</option>
        </select></label>
      </> : <>
        <Switch label={'开启' + title} disabled={!available && !enabled} checked={enabled} onChange={event => toggle(event.currentTarget.checked)} />
        {!available && <p className="subtle">{renew && !offers.length ? '暂无可续费方案' : '暂无可用支付方式'}</p>}
        {enabled && available && (renew ? <label>续费方案<select name="offer" required defaultValue={p.offerId}>
          {offers.map(offer => <option key={offer.id} value={offer.id}>{offer.name} · {termLabel(offer.duration)} · {billingAmountLabel(offer.price, currency)}</option>)}
        </select></label> : <>
          <label>余额低于（{currency}）<input name="threshold" inputMode="decimal" pattern={billingAmountPattern} defaultValue={p.threshold} required /></label>
          <label>充值至（{currency}）<input name="target" inputMode="decimal" pattern={billingAmountPattern} defaultValue={p.target} required /></label>
        </>)}
        {enabled && available && <p className="subtle">支付方式 · Debug 模拟支付</p>}
        {renew && !enabled && p.autoRenew && <p>当前订阅将保留至到期。</p>}
      </>}
      {error && <p role="alert" className="danger">{error}</p>}
      <div className="dialog-actions"><button type="button" className="chip" onClick={close}>取消</button>
        <button className="primary" disabled={busy || (enabled && !available)}>{busy ? '正在保存…' : '保存'}</button></div>
    </form>
  </Dialog>
}
