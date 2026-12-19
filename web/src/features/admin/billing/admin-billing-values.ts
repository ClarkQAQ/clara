import { clone, create, equals } from '@bufbuild/protobuf'
import { billingDurationSetting, byteSizeSetting, durationNanoseconds } from '../system/admin-settings-values'
import { effectivePlan } from '../../billing/billing-display'
import { DisplayError } from '../../../shared/errors/errors'
import { SubscriptionPlanSchema, SubscriptionTierSchema, type BillingCatalog, type BillingOverview, type SubscriptionPlan, type SubscriptionTier } from '../../../rpc/cloud/v1/billing_pb'
import { tierName } from '../../billing/subscription-card'

export function adminPlanLabel(overview?: BillingOverview) {
  const plan = effectivePlan(overview)
  if (!plan) return
  return plan === overview?.defaultPlan ? plan.name + '（默认）' : plan.name
}

export function newTier(source?: SubscriptionTier) {
  if (!source) return create(SubscriptionTierSchema, {id: crypto.randomUUID(), balanceOnly: true, rights: {storageDisabled: true}})
  const tier = clone(SubscriptionTierSchema, source)
  tier.id = crypto.randomUUID()
  tier.label = ''
  for (const window of tier.windows) window.id = crypto.randomUUID()
  return tier
}

export function tierField(tierId: string, windowId?: string) {
  return windowId ? tierId + '.' + windowId + '.period' : tierId + '.storage'
}

export function tierInput(tier: SubscriptionTier, form: FormData) {
  const windows = tier.balanceOnly || tier.unlimited ? [] : tier.windows.map(window => {
    const period = billingDurationSetting(form, tierField(tier.id, window.id), '重置周期')
    const unchanged = durationNanoseconds(window.period) === durationNanoseconds(period)
    return {...window, name: window.name.trim(), period: unchanged ? window.period : period}
  })
  const rights = tier.rights && {...tier.rights,
    storageBytes: tier.rights.storageDisabled || !tier.rights.storageBytes ? 0n : byteSizeSetting(form, tierField(tier.id), '存储空间', 1n),
  }
  return {...tier, label: tier.label.trim(), price: tier.price.trim(), windows, rights,
    benefits: tier.benefits.map(item => ({...item, text: item.text.trim()}))}
}

export function planInput(plan: SubscriptionPlan, form: FormData) {
  const name = plan.name.trim()
  if (!name) throw new DisplayError('请填写套餐名称')
  if (!plan.tiers.length) throw new DisplayError('请添加档位')
  const notes = plan.notes.map(note => {
    const text = note.text.trim(), linkText = note.linkText.trim(), url = note.url.trim()
    if (!text && !linkText) throw new DisplayError('请填写底注内容')
    if (!!linkText !== !!url) throw new DisplayError('请同时填写链接文字和地址')
    if (url && (!/^https?:\/\//i.test(url) || !URL.canParse(url))) throw new DisplayError('链接地址须为有效的 HTTP 或 HTTPS 网址')
    return {...note, text, linkText, url}
  })
  const labels = new Set<string>()
  const tiers = plan.tiers.map((item, index) => {
    const tier = tierInput(item, form)
    if (plan.tiers.length > 1 && !tier.label) throw new DisplayError('请填写档位 ' + (index + 1) + ' 的名称')
    if (labels.has(tier.label)) throw new DisplayError('档位名称「' + tier.label + '」重复')
    labels.add(tier.label)
    if (tier.price && !/[1-9]/.test(tier.price)) throw new DisplayError('售价须大于零')
    if (tier.benefits.some(item => !item.text)) throw new DisplayError('请填写权益内容')
    if (!tier.unlimited && !tier.balanceOnly && !tier.windows.length) throw new DisplayError('请添加周期额度')
    if (tier.windows.some(window => !window.name)) throw new DisplayError('请填写额度名称')
    return tier
  })
  return {...plan, name, headline: plan.headline.trim(), description: plan.description.trim(), notes, tiers}
}

export function savePlan(catalog: BillingCatalog, plan: SubscriptionPlan, defaultTierId = catalog.defaultTierId) {
  const plans = catalog.plans.slice()
  const index = plans.findIndex(item => item.id === plan.id)
  if (index < 0) plans.push(plan)
  else {
    const previous = plans[index]
    if (equals(SubscriptionPlanSchema, previous, plan)) return {...catalog, defaultTierId}
    const removed = previous.tiers.filter(item => !plan.tiers.some(tier => tier.id === item.id))
    plans[index] = plan
    if (removed.length) {
      plans.push({...previous, id: crypto.randomUUID(), published: false, archived: true, tiers: removed})
    }
  }
  if (!plans.some(item => !item.archived && item.tiers.some(tier => tier.id === defaultTierId))) defaultTierId = ''
  return {...catalog, defaultTierId, plans, tiers: []}
}

function defaultName(catalog: BillingCatalog) {
  if (!catalog.defaultTierId) return ''
  for (const plan of catalog.plans) {
    const tier = plan.tiers.find(item => item.id === catalog.defaultTierId)
    if (tier) return tierName(plan, tier)
  }
  return catalog.tiers.find(tier => tier.id === catalog.defaultTierId)?.name || catalog.defaultTierId
}

export function defaultTierChange(before: BillingCatalog, after: BillingCatalog) {
  if (before.defaultTierId === after.defaultTierId) return
  const previous = defaultName(before)
  const next = defaultName(after)
  if (!next) return {
    title: '取消默认档位', label: '取消默认', danger: true,
    description: '取消「' + previous + '」的默认档位设置后，无有效订阅的账号将立即失去该档位的权益和额度。',
    success: '已取消默认档位',
  }
  const impact = '无有效订阅的账号将立即使用该档位的权益和额度。'
  if (previous) return {
    title: '替换默认档位', label: '替换',
    description: '将默认档位从「' + previous + '」替换为「' + next + '」。' + impact,
    success: '默认档位已替换为「' + next + '」',
  }
  return {
    title: '设置默认档位', label: '设为默认',
    description: '将「' + next + '」设为默认档位。' + impact,
    success: '已将「' + next + '」设为默认档位',
  }
}

export function moveItem<T>(items: T[], from: number, to: number) {
  if (from === to || from < 0 || to < 0 || from >= items.length || to >= items.length) return items
  const result = items.slice()
  result.splice(to, 0, ...result.splice(from, 1))
  return result
}

export function movePlan(catalog: BillingCatalog, from: number, to: number) {
  const active = catalog.plans.filter(plan => !plan.archived)
  const ordered = moveItem(active, from, to)
  if (active === ordered) return catalog
  let next = 0
  return {...catalog, tiers: [], plans: catalog.plans.map(plan => plan.archived ? plan : ordered[next++])}
}
