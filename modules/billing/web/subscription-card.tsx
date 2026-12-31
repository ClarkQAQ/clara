import { quota } from '@clara/containers/web/model'
import { t } from '../../../web/src/shared/i18n'
import { toolLabels } from './tool-rights'
import { useRef, useState, type ReactNode } from 'react'
import {
  Atom, Bot, Box, Brain, BriefcaseBusiness, Calendar, Check, Code, Database, FileText, Gauge, Globe, Image, Layers,
  MessagesSquare, Mic, Search, Shield, Sparkles, Wallet, Wrench, Zap, type LucideIcon,
} from 'lucide-react'
import { durationInputValue, durationUnits } from '@clara/admin/web/system/admin-settings-values'
import { effectivePlan } from './billing-display'
import type { BillingCatalog, BillingOverview, SubscriptionPlan, SubscriptionTier } from '../../../web/src/rpc/cloud/v1/billing_pb'
import './subscription-card.css'

export function termLabel(value: string) {
  if (value === 'monthly') return t('billing.plan.monthly')
  if (value === 'unlimited') return t('billing.plan.permanent')
  const {amount, unit} = durationInputValue(value)
  if (!amount) return value
  const count = Number(amount)
  if (unit === 'd') return t('billing.duration.days', {count})
  if (unit === 'h') return t('billing.duration.hours', {count})
  if (unit === 'm') return t('billing.duration.minutes', {count})
  if (unit === 's') return t('billing.duration.seconds', {count})
  const label = durationUnits.find(item => item.value === unit)?.label
  return amount + ' ' + (label ?? unit)
}

export function capacityLabel(bytes: bigint) {
  if (!bytes) return t('billing.plan.unlimitedStorage')
  const i = Math.min(4, Math.floor(Math.log(Number(bytes)) / Math.log(1024)))
  return Number((Number(bytes) / 1024 ** i).toFixed(2)) + ' ' + ['B','KB','MB','GB','TB'][i]
}

export const benefitIcons: Record<string, LucideIcon> = {
  check: Check, messages: MessagesSquare, brain: Brain, sparkles: Sparkles, bot: Bot, database: Database,
  gauge: Gauge, image: Image, voice: Mic, globe: Globe, tools: Wrench, file: FileText, code: Code,
  briefcase: BriefcaseBusiness, search: Search, atom: Atom, shield: Shield, zap: Zap, calendar: Calendar, layers: Layers, wallet: Wallet,
}
export const benefitIconLabels: Record<string, string> = {
  get check() { return t('billing.icon.check') },
  get messages() { return t('billing.icon.messages') },
  get brain() { return t('billing.icon.memory') },
  get sparkles() { return t('billing.icon.sparkles') },
  get bot() { return t('billing.icon.agent') },
  get database() { return t('billing.icon.storage') },
  get gauge() { return t('billing.icon.quota') },
  get image() { return t('billing.icon.image') },
  get voice() { return t('billing.icon.voice') },
  get globe() { return t('billing.icon.network') },
  get tools() { return t('billing.tool') },
  get file() { return t('billing.icon.document') },
  get code() { return t('billing.icon.code') },
  get briefcase() { return t('billing.icon.work') },
  get search() { return t('common.search') },
  get atom() { return t('billing.icon.atom') },
  get shield() { return t('billing.icon.shield') },
  get zap() { return t('billing.icon.lightning') },
  get calendar() { return t('billing.icon.calendar') },
  get layers() { return t('billing.icon.layers') },
  get wallet() { return t('billing.icon.wallet') },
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
    <h2 ref={title} tabIndex={-1}>{t('billing.plan.upgrade')}</h2>
    <div className="storefront-grid">
      {(more ? [group] : catalog.plans).map(plan => <SubscriptionCard key={plan.id}
        plan={plan} currency={catalog.currency} currentTierId={current} subscribed={!!overview.subscription?.active} buy={buy} />)}
    </div>
    {more && <button className="storefront-more" type="button" onClick={event => {
      title.current?.focus({preventScroll: true})
      event.currentTarget.closest('.dialog-content')?.scrollTo(0, 0)
      expand(true)
    }}>{t('billing.plan.viewAll')}</button>}
    {!catalog.plans.length && <p className="subtle">{t('billing.plan.noPlans')}</p>}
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
  const action = active ? t('billing.plan.yourCurrent') : tier.price ? t(subscribed ? 'billing.plan.switch' : 'billing.plan.start', {plan: tierName(plan, tier)}) : t('billing.plan.unavailable')
  const unit = currency === 'USD' ? 'US$' : currency === 'CNY' ? '¥' : currency
  return <article className="subscription-card" aria-label={name} aria-current={current ? true : undefined}
    data-highlight={!!current || plan.featured || undefined}>
    <header>
      <h3>{name || t('billing.plan.new')}</h3>
      {plan.tiers.length > 1 && <div className="subscription-selector" role="group" aria-label={t('billing.plan.select')}>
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
      <span>{unit}</span><strong>{tier.price}</strong> / {plan.term === 'monthly' ? t('billing.duration.month') : termLabel(plan.term)}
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
  const containers = quota(tier.containersJson)
  const resources = containers && <li><Box aria-hidden="true" /><span>{containers}</span></li>
  if (tier.benefits.length) return <ul>{tier.benefits.map(({icon, text}, index) => {
    const Icon = Object.hasOwn(benefitIcons, icon) ? benefitIcons[icon] : Check
    return <li key={index}><Icon aria-hidden="true" /><span>{text}</span></li>
  })}{resources}</ul>
  const tools = toolLabels(tier.rights)
  return <ul>
    {resources}
    {tier.unlimited && <li><Gauge />{t('billing.plan.unlimited')}</li>}
    {tier.balanceOnly && <li><Gauge />{t('billing.plan.balanceOnly')}</li>}
    {tier.windows.map((item, index) => {
      const period = termLabel(item.period)
      const {amount, unit} = durationInputValue(item.period)
      const name = item.name
      const repeated = name.replaceAll(' ', '') === t('billing.plan.every', {period}).replaceAll(' ', '') ||
        unit === 'd' && (amount === '7' && name === t('billing.plan.weekly') || amount === '1' && name === t('billing.plan.daily'))
      return <li key={item.id || index}><Gauge />{repeated ? t('billing.plan.reset', {name}) : t('billing.plan.window', {name, period})}</li>
    })}
    {tier.rights?.personalAgent && <li><Bot />{t('billing.plan.personal')}</li>}
    {tier.rights && !tier.rights.storageDisabled && <li><Database />{t('billing.plan.storage', {capacity: capacityLabel(tier.rights.storageBytes)})}</li>}
    {tools && <li><Wrench />{tools}</li>}
    {!!tier.rights?.modelIds.length && <li><Sparkles />{t('billing.plan.models', {models: tier.rights.modelIds.join(t('shared.listSeparator'))})}</li>}
  </ul>
}
