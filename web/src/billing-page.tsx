import { useEffect, useState } from 'react'
import { ArrowLeft, ChevronRight, CreditCard, Settings2 } from 'lucide-react'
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
import { billingSections, type BillingSection } from './settings-route'
import { Storefront, tierPurchase } from './subscription-card'
import type { BillingOrder, BillingPreferences, BillingOverview } from './rpc/cloud/v1/billing_pb'
import './billing-page.css'

async function loadBilling(signal: AbortSignal) {
  const [{catalog}, {overview}, {preferences}] = await Promise.all([
    api.getBillingCatalog({}, {signal}), api.getMyBillingOverview({}, {signal}), api.getBillingPreferences({}, {signal}),
  ])
  if (!catalog || !overview || !preferences) throw new DisplayError('计费信息不可用')
  const sub = overview.subscription?.active ? overview.subscription : undefined
  const plan = catalog.plans.find(plan => plan.tiers.some(t => t.id === sub?.tierId))
  const tier = plan?.tiers.find(t => t.id === sub?.tierId)
  const renewable = sub?.endsAt && tier?.price ? tier : undefined
  const autoAvailable = sub?.monthly && preferences.providers.includes('debug') && renewable?.defaultDuration === 'monthly'
  const paused = preferences.autoRenew && (!autoAvailable || preferences.renewalPrice !== renewable?.price)
  const renewalStatus = paused ? 'paused' : preferences.renewalStatus
  return {catalog, overview, preferences, sub, renewable, autoAvailable, renewalStatus}
}

type BillingData = Awaited<ReturnType<typeof loadBilling>>
type BillingOptions = 'topup' | 'debug'
type BillingProps = {section: BillingSection; select: (tab: BillingSection) => void; heading: PageHeadingProps}
const usageTabs = [{id: 'overview', label: '概览'}, {id: 'analysis', label: '分析'}] as const
const historyPages = billingSections.filter(item => item.id !== 'usage' && item.id !== 'subscription')

export default function BillingPage(props: BillingProps | {close: () => void}) {
  const [plans, showPlans] = useState(false)
  const [manage, showManage] = useState(false)
  const [usage, setUsage] = useState<typeof usageTabs[number]['id']>('overview')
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
  const status = <PanelStatus busy={busy && !data} error={error} refresh={refresh} />
  const viewPlans = () => showPlans(true)
  const topup = () => setCheckout({topup: true})
  const direct = 'close' in props
  const page = !direct && props.section
  const record = historyPages.find(item => item.id === page)
  return <>
    {!direct && <>
      <PageHeading {...props.heading} key={'heading-' + props.section} title={record?.label ?? props.heading.title}
        actions={record && <button type="button" className="chip" onClick={() => props.select('subscription')}><ArrowLeft />返回账单</button>} />
      {status}
      {page === 'usage' && <SettingsTabPanels label="使用情况" tabs={usageTabs} active={usage} select={setUsage}>
        {usage === 'analysis' ? <UsageAnalysis /> : data && <UsageOverview data={data} viewPlans={viewPlans}
          topup={topup} configure={() => setOptions('topup')} />}
      </SettingsTabPanels>}
      {data && page === 'subscription' && <BillingSummary data={data} select={props.select} topup={topup}
        redeem={() => setCheckout({redeem: true})} manage={() => showManage(true)} viewPlans={viewPlans} />}
      {record && <BillingHistory key={record.id} view={record.id} actions={record.id === 'orders' && data?.preferences.providers.includes('debug') &&
        <button type="button" className="chip" onClick={() => setOptions('debug')}><Settings2 />模拟支付设置</button>} />}
    </>}
    {data && manage && <ManagePlan data={data} close={() => showManage(false)} viewPlans={viewPlans} buy={setCheckout} />}
    {(plans || direct) && <Dialog className="plans-screen" title="升级套餐" hideTitle close={direct ? props.close : () => showPlans(false)}>
      {status}
      {data && <Storefront catalog={data.catalog} overview={data.overview} buy={setCheckout} />}
    </Dialog>}
    {data && checkout && <Checkout input={checkout} catalog={data.catalog} preferences={data.preferences} close={() => setCheckout(undefined)} />}
    {data && options && <AutomaticOptions mode={options} currency={data.catalog.currency} preferences={data.preferences}
      close={() => setOptions(undefined)} />}
  </>
}

const statusLabels: Record<string, string> = {enabled: '已开启', paused: '已暂停', failed: '扣款失败', expired: '订单已过期', processing: '处理中'}

function PlanRow({data: {overview, sub, renewalStatus}, action, open}: {data: BillingData; action: string; open: () => void}) {
  const {timezone} = usePreferences()
  const renew = renewalStatus === 'enabled'
  const end = sub?.endsAt ? formatAccountTime(sub.endsAt, timezone, {dateStyle: 'long'}) : ''
  const description = sub ? (end ? '你的套餐将于 ' + end + (renew ? ' 自动续订' : ' 到期') : '永久') :
    overview.subscription && overview.subscription.name + ' · 已结束'
  return <SettingRow label={planLabel(overview) || '未订阅'} description={description}>
    <button type="button" className="chip" onClick={open}>{action}</button>
  </SettingRow>
}

function Balance({overview}: {overview: BillingOverview}) {
  return <span title={billingAmountLabel(overview.balance, overview.currency)}>{billingBalanceLabel(overview.balance, overview.currency)}</span>
}

function BillingSummary({data, manage, viewPlans, topup, redeem, select}: {
  data: BillingData; manage: () => void; viewPlans: () => void; topup: () => void; redeem: () => void; select: BillingProps['select']
}) {
  const canManage = data.sub || data.preferences.autoRenew
  return <div className="billing-summary">
    <SettingsGroup>
      <PlanRow data={data} action={canManage ? '管理' : '查看套餐'} open={canManage ? manage : viewPlans} />
    </SettingsGroup>
    <SettingsGroup title="余额" actions={<>
      <button type="button" className="chip" onClick={redeem}>兑换码</button>
      <button type="button" className="chip" onClick={topup}>充值</button>
    </>}>
      <SettingRow label={<Balance overview={data.overview} />} />
    </SettingsGroup>
    <SettingsGroup title="交易记录">
      {historyPages.map(item => <button type="button" className="billing-history-link" key={item.id} onClick={() => select(item.id)}>
        {item.label}<ChevronRight />
      </button>)}
    </SettingsGroup>
  </div>
}

function ManagePlan({data: {overview, sub, preferences: p, renewable, autoAvailable, renewalStatus}, close, viewPlans, buy}: {
  data: BillingData; close: () => void; viewPlans: () => void; buy: (input: CheckoutInput) => void
}) {
  const {timezone} = usePreferences()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const monthly = renewable?.defaultDuration === 'monthly'
  async function toggle(enabled: boolean) {
    setBusy(true)
    setError('')
    try {
      await api.updateBillingPreferences({section: 'renew', preferences: {...p, autoRenew: enabled,
        offerId: renewable ? tierPurchase(renewable).offerId : p.offerId}})
      window.dispatchEvent(new Event('billing-changed'))
    } catch (reason) {setError(errorMessage(reason))} finally {setBusy(false)}
  }
  return <Dialog title="管理套餐" hideTitle className="manage-plan" close={close} closeDisabled={busy}>
    <CreditCard aria-hidden="true" />
    <h2>管理套餐</h2>
    <dl>
      <div><dt>你的套餐</dt><dd>{planLabel(overview) || '未订阅'}</dd></div>
      {sub && <>
        <div><dt>生效时间</dt><dd>{formatAccountTime(sub.startsAt, timezone)}</dd></div>
        <div><dt>到期时间</dt><dd>{subscriptionEndLabel(sub.endsAt, timezone)}</dd></div>
      </>}
      {renewable && <div><dt>续费金额</dt><dd>{billingAmountLabel(renewable.price, overview.currency)}{monthly ? ' / 月' : ' · 永久'}</dd></div>}
      {(autoAvailable || p.autoRenew || renewalStatus) && <div><dt>自动续费</dt><dd>
        {statusLabels[renewalStatus] ?? '已关闭'}
        <Switch label="自动续费" visuallyHiddenLabel checked={p.autoRenew} disabled={busy || (!autoAvailable && !p.autoRenew)}
          onChange={event => void toggle(event.currentTarget.checked)} />
      </dd></div>}
    </dl>
    {error && <p role="alert" className="danger">{error}</p>}
    <div className="dialog-actions">
      {renewable && <button type="button" className="chip" disabled={busy} onClick={() => buy(tierPurchase(renewable))}>{monthly ? '续费' : '转为永久'}</button>}
      <button type="button" className="primary" disabled={busy} onClick={viewPlans}>查看套餐</button>
    </div>
  </Dialog>
}

function UsageOverview({data, viewPlans, topup, configure}: {
  data: BillingData; viewPlans: () => void; topup: () => void; configure: () => void
}) {
  const {overview, preferences: p} = data
  const {timezone} = usePreferences()
  const plan = effectivePlan(overview)
  const debug = p.providers.includes('debug')
  const money = (value: string) => billingAmountLabel(value, overview.currency)
  return <div className="billing-summary">
    <SettingsGroup title="当前套餐"><PlanRow data={data} action="查看套餐" open={viewPlans} /></SettingsGroup>
    <SettingsGroup title="套餐限额" className="usage-limits">
      {!plan || plan.balanceOnly ? <p>按余额计费</p> : plan.unlimited ? <p>不限使用额度</p> :
        plan.windows.map((item, i) => <div key={i} className="usage-quota">
          <span>{item.name}</span>
          <div className="usage-line">
            <span>{item.resetsAt > 0n && formatAccountTime(item.resetsAt, timezone) + ' 重置'}</span>
            <span>剩余 {+item.remainingPercent.toFixed(1)}%</span>
          </div>
          <progress value={item.remainingPercent} max={100} aria-label={item.name + '剩余额度'} />
        </div>)}
    </SettingsGroup>
    <SettingsGroup title="余额">
      <SettingRow label={<Balance overview={overview} />}>
        <button type="button" className="chip" onClick={topup}>充值</button>
      </SettingRow>
      {(debug || p.topupStatus || p.autoTopup) && <SettingRow label="自动充值"
        description={p.autoTopup ? '余额低于 ' + money(p.threshold) + '，充值至 ' + money(p.target) : undefined}>
        <span>{statusLabels[!debug && p.autoTopup ? 'paused' : p.topupStatus] ?? '已关闭'}</span>
        <button className="chip" type="button" onClick={configure}>管理</button>
      </SettingRow>}
    </SettingsGroup>
  </div>
}

function AutomaticOptions({mode, currency, preferences: p, close}: {
  mode: BillingOptions; currency: string; preferences: BillingPreferences; close: () => void
}) {
  const available = p.providers.includes('debug')
  const [enabled, toggle] = useState(p.autoTopup)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const title = mode === 'topup' ? '自动充值' : '模拟支付设置'
  async function save(form: FormData) {
    const value = (key: string) => String(form.get(key) ?? '').trim()
    if (enabled && mode === 'topup' && billingUnits(value('target')) <= billingUnits(value('threshold'))) {
      setError('充值目标需高于余额阈值')
      return
    }
    setBusy(true)
    setError('')
    try {
      const change = mode === 'topup' ?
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
        {!available && <p className="subtle">暂无可用支付方式</p>}
        {enabled && available && <>
          <label>余额低于（{currency}）<input name="threshold" inputMode="decimal" pattern={billingAmountPattern} defaultValue={p.threshold} required /></label>
          <label>充值至（{currency}）<input name="target" inputMode="decimal" pattern={billingAmountPattern} defaultValue={p.target} required /></label>
        </>}
        {enabled && available && <p className="subtle">支付方式 · Debug 模拟支付</p>}
      </>}
      {error && <p role="alert" className="danger">{error}</p>}
      <div className="dialog-actions"><button type="button" className="chip" onClick={close}>取消</button>
        <button className="primary" disabled={busy || (enabled && !available)}>{busy ? '正在保存…' : '保存'}</button></div>
    </form>
  </Dialog>
}
