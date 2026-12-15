import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { createModelPriceDraft, createTimeRangeDraft, modelPriceInput } from './src/admin-model-pricing-values'
import { billingDurationSetting } from './src/admin-settings-values'
import { inputTerm, moveTier, saveTier, subscriptionInput, validateSubscription } from './src/admin-billing-values'
import { BillingCatalogSchema, BillingOverviewSchema, SubscriptionTierSchema } from './src/rpc/cloud/v1/billing_pb'
import {
  billingAmountLabel, billingBalanceLabel, billingUnits, effectivePlan, nextBillingUpdate, planLabel,
  requestSourceLabel, requestUsageLabel, subscriptionEndLabel, toolQuantityLabel, topupSavings,
} from './src/billing-display'
import { SubscriptionCard } from './src/subscription-card'
import { ModelPriceSchema } from './src/rpc/cloud/v1/models_pb'

test('tool usage is shown with its own units and keeps model token counts separate', () => {
  expect(requestSourceLabel('tool')).toBe('工具')
  expect(requestUsageLabel({kind: 'web_search', quantity: 0n})).toBe('0 次')
  expect(requestUsageLabel({kind: 'web_fetch', quantity: 1n})).toBe('1 次')
  expect(requestUsageLabel({kind: 'speech', quantity: 89n})).toBe('89 计费字符')
  expect(requestUsageLabel({kind: 'asr', quantity: 120n})).toBe('120 秒')
  expect(toolQuantityLabel('document_ocr', 2n)).toBe('2 页')
  expect(requestUsageLabel({kind: 'document_ocr'})).toBe('—')
  expect(requestUsageLabel({kind: 'model', inputTokens: 12n, outputTokens: 2n})).toBe('12 / 2')
})

test('top-up comparisons preserve exact amounts and never overstate a discount', () => {
  expect(billingUnits('9007199254740993.00000000000001') - billingUnits('9007199254740993')).toBe(1n)
  expect(topupSavings('90', '100')).toBe('节省 10%')
  expect(topupSavings('0.00000000000002', '0.00000000000003')).toBe('节省 33%')
  expect(topupSavings('1', '1')).toBe('')
  expect(topupSavings('2', '1')).toBe('')
})

test('legacy model pricing shows interval names and saves custom names', () => {
  const draft = createModelPriceDraft(create(ModelPriceSchema, {
    input: '1', output: '2',
    weeklySchedule: {timezone: 'UTC', rules: [{weekdays: [6, 5], allDay: true, input: '0.5', output: '1'}]},
  }))
  expect(draft.name).toBe('\u9ED8\u8BA4\u4EF7\u683C')
  expect(draft.rules[0].name).toBe('\u65F6\u6BB5 1')

  draft.name = ' \u5DE5\u4F5C\u65E5 '
  draft.rules[0].name = ' \u5468\u672B\u4F18\u60E0 '
  const input = modelPriceInput(draft)
  expect(input?.name).toBe('\u5DE5\u4F5C\u65E5')
  expect(input?.weeklySchedule?.rules[0]).toMatchObject({name: '\u5468\u672B\u4F18\u60E0', weekdays: [5, 6]})
})

test('legacy model pricing can add a second time range to the same rule', () => {
  const draft = createModelPriceDraft(create(ModelPriceSchema, {
    input: '1', output: '2',
    weeklySchedule: { timezone: 'UTC', rules: [{
      name: 'Off-peak', weekdays: [1, 5], input: '0.5', output: '1', startTime: '06:00', endTime: '08:00',
    }] },
  }))
  const [rule] = draft.rules
  expect(rule.timeRanges).toMatchObject([{ startTime: '06:00', endTime: '08:00' }])

  rule.timeRanges.push(createTimeRangeDraft({ startTime: '22:30', endTime: '02:00' }))
  expect(rule.timeRanges[0].id).not.toBe(rule.timeRanges[1].id)
  expect(modelPriceInput(draft)?.weeklySchedule?.rules).toEqual([{
    name: 'Off-peak', weekdays: [1, 5], allDay: false, input: '0.5', cacheRead: '', output: '1',
    timeRanges: [{ startTime: '06:00', endTime: '08:00' }, { startTime: '22:30', endTime: '02:00' }],
  }])
})

test('all-day model pricing does not save the time range draft', () => {
  const timeRanges = [{ startTime: '06:00', endTime: '08:00' }, { startTime: '22:30', endTime: '02:00' }]
  const draft = createModelPriceDraft(create(ModelPriceSchema, {
    input: '1', output: '2',
    weeklySchedule: { rules: [{
      name: 'Off-peak', weekdays: [1], input: '0.5', output: '1', timeRanges,
    }] },
  }))
  const [rule] = draft.rules
  rule.allDay = true
  expect(modelPriceInput(draft)?.weeklySchedule?.rules[0]).toMatchObject({ allDay: true, timeRanges: [] })

  rule.allDay = false
  expect(modelPriceInput(draft)?.weeklySchedule?.rules[0].timeRanges).toEqual(timeRanges)
})

test('tier editing preserves IDs and exact amounts with independent reset periods and purchase terms', () => {
  const draft = create(SubscriptionTierSchema, {
    id: 'pro', name: ' 专业版 ', published: true,
    offers: [{id: 'month', name: '月付', price: '19.90'}, {id: 'forever', name: '终身', price: '300'}],
    windows: [
      {id: 'short', name: '短周期', amount: '0.00000000000001'},
      {id: 'weekly', name: '每周', amount: '9007199254740993.50'},
    ],
    rights: {personalAgent: true, modelIds: ['private']},
  })
  const form = new FormData()
  for (const [name, amount, unit] of [
    ['duration', '30', 'd'], ['monthTerm', '31', 'd'], ['shortPeriod', '5', 'h'], ['weeklyPeriod', '7', 'd'], ['storage', '1.5', 'G'],
  ]) {
    form.set(name, amount)
    form.set(name + 'Unit', unit)
  }
  form.set('foreverTermPermanent', 'on')
  const input = subscriptionInput(draft, form)
  validateSubscription(input)
  expect(input).toMatchObject({
    id: 'pro', name: '专业版', defaultDuration: '2592000000000000ns', published: true,
    offers: [
      {id: 'month', name: '月付', duration: '2678400000000000ns', price: '19.90'},
      {id: 'forever', name: '终身', duration: 'unlimited', price: '300'},
    ],
    windows: [
      {id: 'short', name: '短周期', period: '18000000000000ns', amount: '0.00000000000001'},
      {id: 'weekly', name: '每周', period: '604800000000000ns', amount: '9007199254740993.50'},
    ],
    rights: {personalAgent: true, storageBytes: 1610612736n, modelIds: ['private']},
  })
  expect(draft.name).toBe(' 专业版 ')
})

test('permanent terms and unlimited or balance-only model usage stay independent', () => {
  const draft = create(SubscriptionTierSchema, {id: 'basic', name: '标准版', windows: [{id: 'week', name: '每周', amount: '10'}]})
  const form = new FormData()
  form.set('durationPermanent', 'on')
  form.set('weekPeriod', '7')
  form.set('weekPeriodUnit', 'd')
  expect(inputTerm(form, 'duration', '订阅时长')).toBe('unlimited')
  expect(subscriptionInput(draft, form)).toMatchObject({
    defaultDuration: 'unlimited', unlimited: false,
    windows: [{id: 'week', name: '每周', period: '604800000000000ns', amount: '10'}],
  })
  expect(subscriptionInput({...draft, balanceOnly: true}, form).windows).toEqual([])
  expect(subscriptionInput({...draft, unlimited: true}, form).windows).toEqual([])
  expect(() => validateSubscription({...draft, windows: []})).toThrow('请添加周期额度')
})

test('publishing without offers is valid but configured offers still need a price', () => {
  const tier = create(SubscriptionTierSchema, {id: 'free', name: '免费', published: true, defaultDuration: 'unlimited', balanceOnly: true})
  validateSubscription(tier)
  const catalog = saveTier(create(BillingCatalogSchema), tier, true)
  expect(catalog.defaultTierId).toBe('free')
  expect(catalog.tiers[0]).toMatchObject({published: true, offers: []})
  const invalid = create(SubscriptionTierSchema, {...tier, offers: [{name: '月付', price: '0'}]})
  expect(() => validateSubscription(invalid)).toThrow('请为每个购买期限填写名称和大于零的售价')
})

test('moving and archiving a default tier preserves unrelated catalog entries', () => {
  const catalog = create(BillingCatalogSchema, {
    revision: 7n, defaultTierId: 'pro', topups: [{id: 'credit', price: '50', amount: '60'}],
    tiers: [{id: 'basic'}, {id: 'legacy', archived: true}, {id: 'pro'}],
  })
  const moved = moveTier(catalog, catalog.tiers[2], -1)
  expect(moved.tiers.map(item => item.id)).toEqual(['pro', 'legacy', 'basic'])
  expect(moved.defaultTierId).toBe('pro')
  const archived = saveTier(moved, {...moved.tiers[0], archived: true})
  expect(archived.defaultTierId).toBe('')
  expect(archived.topups).toEqual(catalog.topups)
  expect(archived.revision).toBe(7n)
  expect(catalog.tiers[2].archived).toBe(false)
  expect(catalog.defaultTierId).toBe('pro')
  expect(saveTier(archived, {...archived.tiers[0], archived: false}).defaultTierId).toBe('')
})

test('an unpublished tier can replace or clear the default without changing other tiers', () => {
  const catalog = create(BillingCatalogSchema, {defaultTierId: 'pro', tiers: [{id: 'pro', published: true}]})
  const free = create(SubscriptionTierSchema, {id: 'free', balanceOnly: true, rights: {storageDisabled: true}})
  const updated = saveTier(catalog, free, true)
  expect(updated.defaultTierId).toBe('free')
  expect(updated.tiers[0]).toEqual(catalog.tiers[0])
  expect(saveTier(updated, {...free, name: '入门'}).defaultTierId).toBe('free')
  expect(saveTier(updated, updated.tiers[0], false).defaultTierId).toBe('free')
  expect(saveTier(updated, free, false).defaultTierId).toBe('')
})

test('default allowances apply only without an active subscription and ignore subscription dates', () => {
  const overview = create(BillingOverviewSchema, {
    subscription: {tierId: 'pro', name: '专业', active: true, endsAt: 5000n, windows: [{resetsAt: 7000n}]},
    defaultPlan: {tierId: 'free', name: '入门', windows: [{resetsAt: 8000n}, {resetsAt: 6000n}]},
  })
  expect(effectivePlan(overview)).toBe(overview.subscription)
  expect(planLabel(overview)).toBe('专业')
  expect(nextBillingUpdate(overview)).toBe(5000)
  overview.subscription!.active = false
  expect(effectivePlan(overview)).toBe(overview.defaultPlan)
  expect(planLabel(overview)).toBe('入门（默认）')
  expect(nextBillingUpdate(overview)).toBe(6000)
  overview.defaultPlan = undefined
  expect(effectivePlan(overview)).toBeUndefined()
  expect(planLabel(overview)).toBeUndefined()
  expect(nextBillingUpdate(overview)).toBe(Infinity)
})

test('tier cards distinguish disabled, limited and unlimited storage and keep purchase actions above benefits', () => {
  const render = (storageDisabled: boolean, storageBytes: bigint) => {
    const tier = create(SubscriptionTierSchema, {balanceOnly: true, rights: {storageDisabled, storageBytes}})
    return renderToStaticMarkup(createElement(SubscriptionCard, {tier, currency: 'CNY', footer: '编辑'}, '购买'))
  }
  const disabled = render(true, 0n)
  expect(disabled).not.toContain('存储空间')
  expect(disabled.indexOf('购买')).toBeLessThan(disabled.indexOf('按余额计费'))
  expect(disabled.indexOf('编辑')).toBeGreaterThan(disabled.indexOf('按余额计费'))
  expect(render(false, 1024n)).toContain('1 KB 存储空间')
  expect(render(false, 0n)).toContain('不限容量 存储空间')
})

test('billing expiry shows a permanent term and keeps finite times in the account timezone', () => {
  expect(subscriptionEndLabel(0n, 'Asia/Shanghai')).toBe('永不过期')
  expect(subscriptionEndLabel(86400000n, 'Asia/Shanghai')).toContain('08:00:00')
})

test('subscription durations require whole milliseconds', () => {
  const form = new FormData()
  form.set('period', '1.001')
  form.set('periodUnit', 'ms')
  expect(() => billingDurationSetting(form, 'period', '\u91CD\u7F6E\u5468\u671F')).toThrow('\u91CD\u7F6E\u5468\u671F\u987B\u7CBE\u786E\u5230\u6574\u6BEB\u79D2')
})

test('currency labels distinguish missing, zero, and tiny values without losing precision', () => {
  expect(billingAmountLabel(undefined, 'USD')).toBe('—')
  expect(billingAmountLabel('0', 'USD')).toBe('$ 0')
  expect(billingAmountLabel('-0.00000000000001', 'USD')).toBe('-$ 0.00000000000001')
  expect(billingAmountLabel('0.00000000000001', 'CNY')).toBe('0.00000000000001 \u5143')
  expect(billingAmountLabel('10', 'JPY')).toBe('10 JPY')
  expect(billingAmountLabel('10.005', '')).toBe('10.005')
})

test('balance labels round to cents and omit trailing zeroes', () => {
  expect(billingBalanceLabel('99.98668168', 'CNY')).toBe('99.99 \u5143')
  expect(billingBalanceLabel('10', 'CNY')).toBe('10 \u5143')
  expect(billingBalanceLabel('10.500000', 'USD')).toBe('$ 10.5')
  expect(billingBalanceLabel('-9.995', 'USD')).toBe('-$ 10')
  expect(billingBalanceLabel('0.005', 'USD')).toBe('$ 0.01')
  expect(billingBalanceLabel('-0.0049', 'CNY')).toBe('0 \u5143')
  expect(billingBalanceLabel('9007199254740993.995', 'CNY')).toBe('9007199254740994 \u5143')
  expect(billingBalanceLabel('12.345', 'JPY')).toBe('12.35 JPY')
  expect(billingBalanceLabel(undefined, 'CNY')).toBe('—')
})
