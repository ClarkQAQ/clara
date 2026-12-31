import { t } from '../../../../web/src/shared/i18n'
import { clone, create, equals } from '@bufbuild/protobuf'
import { millisecondSetting, byteSizeSetting, durationNanoseconds } from '../system/admin-settings-values'
import { parsePolicy } from '@clara/containers/web/model'
import { effectivePlan } from '@clara/billing/web/billing-display'
import { DisplayError } from '../../../../web/src/shared/errors/errors'
import { SubscriptionPlanSchema, SubscriptionTierSchema, type BillingCatalog, type BillingOverview, type SubscriptionPlan, type SubscriptionTier } from '../../../../web/src/rpc/cloud/v1/billing_pb'
import { tierName } from '@clara/billing/web/subscription-card'

export function adminPlanLabel(overview?: BillingOverview) {
  const plan = effectivePlan(overview)
  if (!plan) return
  return plan === overview?.defaultPlan ? t('admin.tier.defaultName', {name: plan.name}) : plan.name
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
    const period = millisecondSetting(form, tierField(tier.id, window.id), t('admin.quota.period'))
    const unchanged = durationNanoseconds(window.period) === durationNanoseconds(period)
    return {...window, name: window.name.trim(), period: unchanged ? window.period : period}
  })
  const rights = tier.rights && {...tier.rights,
    storageBytes: tier.rights.storageDisabled || !tier.rights.storageBytes ? 0n : byteSizeSetting(form, tierField(tier.id), t('admin.storage'), 1n),
  }
  return {...tier, label: tier.label.trim(), price: tier.price.trim(), windows, rights,
    benefits: tier.benefits.map(item => ({...item, text: item.text.trim()}))}
}

export function planInput(plan: SubscriptionPlan, form: FormData) {
  const name = plan.name.trim()
  if (!name) throw new DisplayError(() => t('admin.plan.missingName'))
  if (!plan.tiers.length) throw new DisplayError(() => t('admin.plan.missingTier'))
  const notes = plan.notes.map(note => {
    const text = note.text.trim(), linkText = note.linkText.trim(), url = note.url.trim()
    if (!text && !linkText) throw new DisplayError(() => t('admin.note.missingText'))
    if (!!linkText !== !!url) throw new DisplayError(() => t('admin.note.incomplete'))
    if (url && (!/^https?:\/\//i.test(url) || !URL.canParse(url))) throw new DisplayError(() => t('admin.note.invalidURL'))
    return {...note, text, linkText, url}
  })
  const labels = new Set<string>()
  const tiers = plan.tiers.map((item, index) => {
    const tier = tierInput(item, form)
    const policy = parsePolicy(tier.containersJson)
    if (policy?.count && !policy.nodeIds?.length) throw new DisplayError(() => t('container.nodeRequired'))
    if (!policy?.count) tier.containersJson = ''
    if (plan.tiers.length > 1 && !tier.label) throw new DisplayError(() => t('admin.tier.missingName', {index: index + 1}))
    if (labels.has(tier.label)) throw new DisplayError(() => t('admin.tier.duplicate', {name: tier.label}))
    labels.add(tier.label)
    if (tier.price && !/[1-9]/.test(tier.price)) throw new DisplayError(() => t('admin.tier.invalidPrice'))
    if (tier.benefits.some(item => !item.text)) throw new DisplayError(() => t('admin.tier.missingBenefit'))
    if (!tier.unlimited && !tier.balanceOnly && !tier.windows.length) throw new DisplayError(() => t('admin.tier.missingQuota'))
    if (tier.windows.some(window => !window.name)) throw new DisplayError(() => t('admin.tier.missingQuotaName'))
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
  return {...catalog, defaultTierId, plans}
}

function defaultName(catalog: BillingCatalog) {
  if (!catalog.defaultTierId) return ''
  for (const plan of catalog.plans) {
    const tier = plan.tiers.find(item => item.id === catalog.defaultTierId)
    if (tier) return tierName(plan, tier)
  }
  return catalog.defaultTierId
}

export function defaultTierChange(before: BillingCatalog, after: BillingCatalog) {
  if (before.defaultTierId === after.defaultTierId) return
  const previous = defaultName(before)
  const next = defaultName(after)
  if (!next) return {
    title: t('admin.tier.clearDefault'), label: t('admin.tier.removeDefault'), danger: true,
    description: t('admin.tier.removeDefaultNotice', {name: previous}),
    success: t('admin.tier.removedDefault'),
  }
  const impact = t('admin.tier.defaultBenefits')
  if (previous) return {
    title: t('admin.tier.replaceDefault'), label: t('admin.replace'),
    description: t('admin.tier.replaceDefaultNotice', {current: previous, next, notice: impact}),
    success: t('admin.tier.defaultReplaced', {name: next}),
  }
  return {
    title: t('admin.tier.chooseDefault'), label: t('admin.tier.makeDefault'),
    description: t('admin.tier.makeDefaultNotice', {name: next, notice: impact}),
    success: t('admin.tier.defaultSet', {name: next}),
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
  return {...catalog, plans: catalog.plans.map(plan => plan.archived ? plan : ordered[next++])}
}
