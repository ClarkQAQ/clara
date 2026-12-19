import { toolLabels } from './tool-rights'
import { useRef, useState, type ReactNode } from 'react'
import {
  Atom, Bot, Brain, BriefcaseBusiness, Calendar, Check, Code, Database, FileText, Gauge, Globe, Image, Layers,
  MessagesSquare, Mic, Search, Shield, Sparkles, Wallet, Wrench, Zap, type LucideIcon,
} from 'lucide-react'
import { durationInputValue, durationUnits } from '../admin/system/admin-settings-values'
import { effectivePlan } from './billing-display'
import type { BillingCatalog, BillingOverview, SubscriptionPlan, SubscriptionTier } from '../../rpc/cloud/v1/billing_pb'
import './subscription-card.css'

export function termLabel(value: string) {
  if (value === 'monthly') return '月付'
  if (value === 'unlimited') return '永久'
  const {amount, unit} = durationInputValue(value)
  if (!amount) return value
  const label = unit === 'h' ? '小时' : unit === 'm' ? '分钟' : durationUnits.find(item => item.value === unit)?.label
  return amount + ' ' + (label ?? unit)
}

export function capacityLabel(bytes: bigint) {
  if (!bytes) return '不限容量'
  const i = Math.min(4, Math.floor(Math.log(Number(bytes)) / Math.log(1024)))
  return Number((Number(bytes) / 1024 ** i).toFixed(2)) + ' ' + ['B','KB','MB','GB','TB'][i]
}

export const benefitIcons: Record<string, LucideIcon> = {
  check: Check, messages: MessagesSquare, brain: Brain, sparkles: Sparkles, bot: Bot, database: Database,
  gauge: Gauge, image: Image, voice: Mic, globe: Globe, tools: Wrench, file: FileText, code: Code,
  briefcase: BriefcaseBusiness, search: Search, atom: Atom, shield: Shield, zap: Zap, calendar: Calendar, layers: Layers, wallet: Wallet,
}
export const benefitIconLabels: Record<string, string> = {
  check: '对勾', messages: '消息', brain: '记忆', sparkles: '星光', bot: '智能体', database: '存储',
  gauge: '额度', image: '图像', voice: '语音', globe: '网络', tools: '工具', file: '文档', code: '代码',
  briefcase: '工作', search: '搜索', atom: '原子', shield: '防护', zap: '闪电', calendar: '日历', layers: '图层', wallet: '钱包',
}

export function tierName(plan: SubscriptionPlan, tier: SubscriptionTier) {
  return [plan.name, tier.label].filter(Boolean).join(' ')
}

export function tierPurchase(tier: SubscriptionTier) {
  return {tierId: tier.id, offerId: tier.offers[0]?.id || tier.id}
}
type BuyTier = (input: ReturnType<typeof tierPurchase>) => void

export function Storefront({catalog, overview, buy}: {
  catalog: BillingCatalog; overview: BillingOverview; buy: BuyTier
}) {
  const title = useRef<HTMLHeadingElement>(null)
  const [expanded, expand] = useState(false)
  const current = effectivePlan(overview)?.tierId
  const group = catalog.plans.find(plan => plan.tiers.some(tier => tier.id === current))
  const more = !expanded && group && catalog.plans.length > 1
  return <section className="storefront">
    <h2 ref={title} tabIndex={-1}>升级套餐</h2>
    <div className="storefront-grid">
      {(more ? [group] : catalog.plans).map(plan => <SubscriptionCard key={plan.id}
        plan={plan} currency={catalog.currency} currentTierId={current} subscribed={!!overview.subscription?.active} buy={buy} />)}
    </div>
    {more && <button className="storefront-more" type="button" onClick={event => {
      title.current?.focus({preventScroll: true})
      event.currentTarget.closest('.dialog-content')?.scrollTo(0, 0)
      expand(true)
    }}>查看所有套餐</button>}
    {!catalog.plans.length && <p className="subtle">暂无可选套餐</p>}
  </section>
}

export function SubscriptionCard({plan, currency, footer, tierId, onTierChange, currentTierId, subscribed, buy}: {
  plan: SubscriptionPlan
  currency: string
  footer?: ReactNode
  tierId?: string
  onTierChange?: (id: string) => void
  currentTierId?: string
  subscribed?: boolean
  buy?: BuyTier
}) {
  const [selected, select] = useState<string>()
  const current = plan.tiers.find(item => item.id === currentTierId)
  const tier = plan.tiers.find(item => item.id === (tierId ?? selected)) ?? current ?? plan.tiers[0]
  if (!tier) return null
  const name = plan.tiers.length === 1 ? tierName(plan, tier) : plan.name
  const active = current === tier && (subscribed || !tier.price)
  const action = active ? '你的当前套餐' : tier.price ? (subscribed ? '切换到 ' : '开通 ') + tierName(plan, tier) : '暂不可购买'
  const unit = currency === 'USD' ? 'US$' : currency === 'CNY' ? '¥' : currency
  return <article className="subscription-card" aria-label={name} aria-current={current ? true : undefined}
    data-highlight={!!current || plan.featured || undefined}>
    <header>
      <h3>{name || '新套餐'}</h3>
      {plan.tiers.length > 1 && <div className="subscription-selector" role="group" aria-label="选择档位">
        {plan.tiers.map((item, i) => <button type="button" key={item.id} aria-pressed={tier === item}
          onClick={() => (onTierChange ?? select)(item.id)}>{item.label || i + 1}</button>)}
      </div>}
    </header>
    <div className="subscription-intro">
      {plan.headline && <strong>{plan.headline}</strong>}
      {plan.description && <p>{plan.description}</p>}
    </div>
    {buy && tier.price && !active ?
      <button type="button" className="storefront-action" onClick={() => buy(tierPurchase(tier))}>{action}</button> :
      <span className="storefront-action" data-muted={active || !tier.price || undefined}>{action}</span>}
    <div className="subscription-price">{tier.price ? <>
      <span>{unit}</span><strong>{tier.price}</strong> / {plan.term === 'monthly' ? '月' : termLabel(plan.term)}
    </> : termLabel(plan.term)}</div>
    <TierBenefits tier={tier} />
    <div className="subscription-notes">
      {plan.notes.map((note, index) => <p key={index}>{note.text}
        {note.linkText && <a href={/^https?:\/\//i.test(note.url) ? note.url : undefined} target="_blank" rel="noreferrer">{note.linkText}</a>}
      </p>)}
    </div>
    {footer && <footer className="subscription-card-action">{footer}</footer>}
  </article>
}

function TierBenefits({tier}: {tier: SubscriptionTier}) {
  if (tier.benefits.length) return <ul>{tier.benefits.map(({icon, text}, index) => {
    const Icon = Object.hasOwn(benefitIcons, icon) ? benefitIcons[icon] : Check
    return <li key={index}><Icon aria-hidden="true" /><span>{text}</span></li>
  })}</ul>
  const tools = toolLabels(tier.rights)
  return <ul>
    {tier.unlimited && <li><Gauge />不限使用额度</li>}
    {tier.balanceOnly && <li><Gauge />按余额计费</li>}
    {tier.windows.map((item, index) => {
      const period = termLabel(item.period)
      const matches = item.name.replaceAll(' ', '') === '每' + period.replaceAll(' ', '') ||
        item.name === '每周' && period === '7 天' || item.name === '每天' && period === '1 天'
      return <li key={item.id || index}><Gauge />{matches ? item.name + '重置' : item.name + ' · 每 ' + period + '重置'}</li>
    })}
    {tier.rights?.personalAgent && <li><Bot />个人 Agent 和自动化</li>}
    {tier.rights && !tier.rights.storageDisabled && <li><Database />{capacityLabel(tier.rights.storageBytes)} 存储空间</li>}
    {tools && <li><Wrench />{tools}</li>}
    {!!tier.rights?.modelIds.length && <li><Sparkles />可用模型 · {tier.rights.modelIds.join('、')}</li>}
  </ul>
}
