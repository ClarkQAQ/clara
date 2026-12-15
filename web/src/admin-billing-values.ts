import { billingDurationSetting, byteSizeSetting, unlimitedSubscriptionDuration } from './admin-settings-values'
import { DisplayError } from './errors'
import type { BillingCatalog, SubscriptionTier } from './rpc/cloud/v1/billing_pb'

export function inputTerm(form: FormData, name: string, label: string) {
  return form.has(name + 'Permanent') ? unlimitedSubscriptionDuration : billingDurationSetting(form, name, label)
}

export function subscriptionInput(draft: SubscriptionTier, form: FormData) {
  const windows = draft.balanceOnly || draft.unlimited ? [] : draft.windows.map(window => ({
    ...window, name: window.name.trim(), period: billingDurationSetting(form, window.id + 'Period', '重置周期'),
  }))
  const offers = draft.offers.map(offer => ({
    ...offer, name: offer.name.trim(), duration: inputTerm(form, offer.id + 'Term', '购买期限'),
  }))
  const rights = draft.rights && {...draft.rights,
    storageBytes: form.has('storage') ? byteSizeSetting(form, 'storage', '存储空间', 1n) : 0n,
  }
  return {...draft, name: draft.name.trim(), description: draft.description.trim(), windows, offers, rights,
    defaultDuration: inputTerm(form, 'duration', '默认时长')}
}

export function validateSubscription(tier: SubscriptionTier) {
  if (!tier.name) throw new DisplayError('请填写档位名称')
  if (tier.offers.some(offer => !offer.name || !/[1-9]/.test(offer.price))) {
    throw new DisplayError('请为每个购买期限填写名称和大于零的售价')
  }
  if (!tier.unlimited && !tier.balanceOnly && !tier.windows.length) throw new DisplayError('请添加周期额度')
  if (tier.windows.some(window => !window.name)) throw new DisplayError('请填写额度名称')
}

export function saveTier(catalog: BillingCatalog, tier: SubscriptionTier, isDefault = catalog.defaultTierId === tier.id) {
  const tiers = catalog.tiers.slice()
  const index = tiers.findIndex(item => item.id === tier.id)
  if (index < 0) tiers.push(tier)
  else tiers[index] = tier
  let defaultTierId = catalog.defaultTierId
  if (isDefault && !tier.archived) defaultTierId = tier.id
  else if (defaultTierId === tier.id) defaultTierId = ''
  return {...catalog, defaultTierId, tiers}
}

export function moveTier(catalog: BillingCatalog, tier: SubscriptionTier, step: -1 | 1) {
  const tiers = catalog.tiers.slice()
  const index = tiers.indexOf(tier)
  let target = index + step
  while (tiers[target]?.archived) target += step
  if (index < 0 || !tiers[target]) return catalog
  tiers[index] = tiers[target]
  tiers[target] = tier
  return {...catalog, tiers}
}
