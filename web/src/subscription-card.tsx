import { toolLabels } from './tool-rights'
import { useState, type ReactNode } from 'react'
import { Bot, Check, Database, Gauge, Sparkles, Wrench } from 'lucide-react'
import { durationInputValue, durationUnits } from './admin-settings-values'
import { billingAmountLabel } from './billing-display'
import type { SubscriptionTier } from './rpc/cloud/v1/billing_pb'
import './subscription-card.css'

export function termLabel(value: string) {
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

export function SubscriptionCard({tier, currency, current, children, footer, offerId, onOfferChange}: {
  tier: SubscriptionTier
  currency: string
  current?: boolean
  children?: ReactNode
  footer?: ReactNode
  offerId?: string
  onOfferChange?: (id: string) => void
}) {
  const [selected, setSelected] = useState('')
  const offer = tier.offers.find(item => item.id === (offerId ?? selected)) ?? tier.offers[0]
  return <article className="subscription-card" data-highlight={current || tier.featured || undefined}>
    <header><h2>{tier.name || '新套餐'}</h2>
      {current ? <span><Check size={14} />当前套餐</span> : tier.featured && <span>推荐</span>}
    {tier.offers.length > 1 && <div className="subscription-periods" role="group" aria-label="购买期限">
      {tier.offers.map(item => <button type="button" key={item.id} aria-pressed={offer?.id === item.id}
        onClick={() => {setSelected(item.id); onOfferChange?.(item.id)}}>{item.name || termLabel(item.duration)}</button>)}
    </div>}
    </header>
    {tier.description && <p>{tier.description}</p>}
    <div className="subscription-price">{offer ? <>
      <strong>{billingAmountLabel(offer.price, currency)}</strong> / {termLabel(offer.duration)}
    </> : termLabel(tier.defaultDuration)}</div>
    {children && <div className="subscription-card-action">{children}</div>}
    <ul>
      {tier.unlimited && <li><Gauge />不限使用额度</li>}
      {tier.balanceOnly && <li><Gauge />按余额计费</li>}
      {tier.windows.map((item, index) => {
        const period = termLabel(item.period)
        const matchesPeriod = item.name.replaceAll(' ', '') === '每' + period.replaceAll(' ', '') ||
          item.name === '每周' && period === '7 天' || item.name === '每天' && period === '1 天'
        const label = matchesPeriod ? item.name + '重置' : item.name + ' · 每 ' + period + '重置'
        return <li key={index}><Gauge /><span>{label}{item.amount && ' · ' + billingAmountLabel(item.amount, currency)}</span></li>
      })}
      {tier.rights?.personalAgent && <li><Bot />个人 Agent 和自动化</li>}
      {tier.rights && !tier.rights.storageDisabled && <li><Database />{capacityLabel(tier.rights.storageBytes)} 存储空间</li>}
      {toolLabels(tier.rights) && <li><Wrench />{toolLabels(tier.rights)}</li>}
      {!!tier.rights?.modelIds.length && <li><Sparkles />{tier.rights.modelIds.join('、')}</li>}
    </ul>
    {footer && <footer className="subscription-card-action">{footer}</footer>}
  </article>
}
