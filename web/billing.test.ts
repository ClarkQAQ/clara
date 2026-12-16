import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { adminPlanLabel } from './src/admin-billing-values'
import { createModelPriceDraft, createTimeRangeDraft, modelPriceInput } from './src/admin-model-pricing-values'
import { billingDurationSetting } from './src/admin-settings-values'
import { usagePeriod } from './src/usage-chart'
import { UsageDaySchema } from './src/rpc/cloud/v1/observability_pb'
import { BillingCatalogSchema, BillingOverviewSchema, SubscriptionPlanSchema } from './src/rpc/cloud/v1/billing_pb'
import {
  billingAmountLabel, billingBalanceLabel, billingUnits, effectivePlan, nextBillingUpdate, planLabel,
  requestSourceLabel, requestUsageLabel, subscriptionEndLabel, toolQuantityLabel, topupSavings,
} from './src/billing-display'
import { Storefront, SubscriptionCard, termLabel, tierPurchase } from './src/subscription-card'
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

test('default allowances apply only without an active subscription and ignore subscription dates', () => {
  const overview = create(BillingOverviewSchema, {
    subscription: {tierId: 'pro', name: '专业', active: true, endsAt: 5000n, windows: [{resetsAt: 7000n}]},
    defaultPlan: {tierId: 'free', name: '入门', windows: [{resetsAt: 8000n}, {resetsAt: 6000n}]},
  })
  expect(effectivePlan(overview)).toBe(overview.subscription)
  expect(planLabel(overview)).toBe('专业')
  expect(adminPlanLabel(overview)).toBe('专业')
  expect(nextBillingUpdate(overview)).toBe(5000)
  overview.subscription!.active = false
  expect(effectivePlan(overview)).toBe(overview.defaultPlan)
  expect(planLabel(overview)).toBe('入门')
  expect(adminPlanLabel(overview)).toBe('入门（默认）')
  expect(nextBillingUpdate(overview)).toBe(6000)
  overview.defaultPlan = undefined
  expect(effectivePlan(overview)).toBeUndefined()
  expect(planLabel(overview)).toBeUndefined()
  expect(adminPlanLabel(overview)).toBeUndefined()
  expect(nextBillingUpdate(overview)).toBe(Infinity)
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

test('admin previews show actual rights unless custom benefits replace them and keep the footer last', () => {
  const plan = create(SubscriptionPlanSchema, {
    name: 'Basic', term: 'unlimited', tiers: [
      {id: 'a', label: '小', balanceOnly: true, rights: {storageDisabled: true}},
      {id: 'b', label: '大', rights: {storageBytes: 1024n, modelIds: ['basic', 'paid']}},
      {id: 'c', label: '不限', rights: {storageBytes: 0n}},
      {id: 'd', label: '专属', unlimited: true, benefits: [{icon: 'brain', text: '增强记忆'}, {icon: 'unknown', text: '自定义权益'}]},
    ], notes: [{text: '底注', linkText: '详情', url: 'https://example.com/terms'}],
  })
  const render = (tierId: string) => renderToStaticMarkup(createElement(SubscriptionCard, {plan, tierId, currency: 'CNY', footer: '编辑'}))
  expect(render('a')).not.toContain('存储空间')
  expect(render('a')).toMatch(/永久.*按余额计费.*底注.*href="https:\/\/example.com\/terms".*详情.*编辑/s)
  expect(render('b')).toContain('1 KB 存储空间')
  expect(render('b')).toContain('可用模型 · basic、paid')
  expect(render('c')).not.toContain('可用模型')
  expect(render('c')).toContain('不限容量 存储空间')
  expect(render('d')).toMatch(/增强记忆.*自定义权益/s)
  expect(render('d')).not.toContain('不限使用额度')
})

test('storefront selects the active tier and initially groups all other plans behind one action', () => {
  const catalog = create(BillingCatalogSchema, {currency: 'USD', plans: [
    {id: 'free', name: 'Free', term: 'unlimited', tiers: [{id: 'f'}]},
    {id: 'pro', name: 'Pro', term: 'monthly', headline: '前沿智能', description: '更多功能', tiers: [
      {id: 'small', label: '100', price: '100', balanceOnly: true},
      {id: 'large', label: '200', price: '200', unlimited: true},
    ]},
  ]})
  const overview = create(BillingOverviewSchema, {subscription: {tierId: 'large', active: true}})
  const render = () => renderToStaticMarkup(createElement(Storefront, {catalog, overview, buy() {}}))
  expect(render()).toMatch(/aria-current="true".*aria-pressed="true">200.*前沿智能.*更多功能.*你的当前套餐.*US\$.*<strong>200<\/strong> \/ 月.*不限使用额度.*查看所有套餐/s)
  expect(render()).not.toContain('Free')
  expect(render()).not.toContain('按余额计费')
  overview.subscription!.active = false
  expect(render()).toMatch(/Free.*暂不可购买.*Pro.*开通 Pro 100.*按余额计费/s)
  expect(render()).not.toContain('查看所有套餐')
  expect(tierPurchase(catalog.plans[1].tiers[1])).toEqual({tierId: 'large', offerId: 'large'})
  expect(termLabel('monthly')).toBe('月付')
  expect(termLabel('720h')).toBe('30 天')
})

test('a priced default remains purchasable and an unpriced default has no checkout action', () => {
  const catalog = create(BillingCatalogSchema, {currency: 'CNY', plans: [
    {name: '基础', term: 'monthly', tiers: [{id: 'a', price: '8', offers: [{id: 'old'}]}]},
  ]})
  const overview = create(BillingOverviewSchema, {defaultPlan: {tierId: 'a'}})
  const render = () => renderToStaticMarkup(createElement(Storefront, {catalog, overview, buy() {}}))
  expect(render()).toMatch(/开通 基础.*¥.*<strong>8<\/strong>/s)
  expect(tierPurchase(catalog.plans[0].tiers[0])).toEqual({tierId: 'a', offerId: 'old'})
  catalog.plans[0].tiers[0].price = ''
  expect(render()).toContain('你的当前套餐')
  expect(render()).not.toContain('<button')
})

test('usage chart takes the last calendar days and sums exact numbers for each metric', () => {
  const days = Array.from({length: 8}, (_, index) => create(UsageDaySchema, {
    count: BigInt(index + 1), tokens: index ? 9007199254740993n : 0n,
  }))
  expect(usagePeriod(days, 7, 'count')).toEqual({values: days.slice(1), maximum: 8n, total: 35n})
  expect(usagePeriod(days, 30, 'tokens').total).toBe(7n * 9007199254740993n)
  expect(usagePeriod([], 7, 'tokens')).toEqual({values: [], maximum: 0n, total: 0n})
})
