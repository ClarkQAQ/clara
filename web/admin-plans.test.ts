import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { defaultTierChange, moveItem, movePlan, newTier, planInput, savePlan, tierField } from './src/admin-billing-values'
import { ChipSelect } from './src/form-controls'
import { BillingCatalogSchema, SubscriptionPlanSchema } from './src/rpc/cloud/v1/billing_pb'

test('default changes name the affected tiers, including when an archive clears the default', () => {
  const catalog = create(BillingCatalogSchema, {plans: [
    {id: 'a', name: 'A', tiers: [{id: 'lite', label: 'Lite'}]},
    {id: 'b', name: 'B', tiers: [{id: 'pro', label: 'Pro'}]},
  ]})
  const first = {...catalog, defaultTierId: 'lite'}
  const second = {...catalog, defaultTierId: 'pro'}
  const set = defaultTierChange(catalog, first)
  expect(set?.title).toBe('设置默认档位')
  expect(set?.description).toContain('「A Lite」')
  expect(set?.description).toContain('无有效订阅')
  const replace = defaultTierChange(first, second)
  expect(replace?.title).toBe('替换默认档位')
  expect(replace?.description).toContain('从「A Lite」替换为「B Pro」')
  expect(replace?.success).toContain('B Pro')
  const archived = savePlan(second, {...second.plans[1], archived: true})
  const cancel = defaultTierChange(second, archived)
  expect(cancel?.title).toBe('取消默认档位')
  expect(cancel?.description).toContain('「B Pro」')
  expect(cancel?.description).toContain('失去')
  expect(defaultTierChange(second, catalog)).toEqual(cancel)
  expect(defaultTierChange(first, savePlan(first, {...first.plans[0], name: 'Renamed'}))).toBeUndefined()
})

test('saving just the default in the editor retains fixed-duration legacy offers and periods', () => {
  const catalog = create(BillingCatalogSchema, {
    tiers: [{id: 'old', defaultDuration: '720h', offers: [{id: 'weekly', price: '4', duration: '168h'}]}],
    plans: [{id: 'old', name: 'Legacy', term: 'monthly', tiers: [{
      id: 'old', rights: {storageDisabled: true}, windows: [{id: 'quota', name: '每周', period: '168h0m0s', amount: '3'}],
    }]}],
  })
  const form = new FormData()
  const period = tierField('old', 'quota')
  form.set(period, '7')
  form.set(period + 'Unit', 'd')
  const plan = planInput(catalog.plans[0], form)
  const updated = savePlan(catalog, plan, 'old')
  expect(updated).toEqual({...catalog, defaultTierId: 'old'})
  expect(updated.tiers).toBe(catalog.tiers)
  expect(savePlan(updated, plan, '')).toEqual(catalog)
  form.set(period, '8')
  const edited = savePlan(catalog, planInput(catalog.plans[0], form), 'old')
  expect(edited.plans[0].tiers[0].windows[0].period).toBe('691200000000000ns')
  expect(edited.tiers).toEqual([])
})

test('an empty model selector can show all models without affecting other chip selectors', () => {
  const options = [{value: 'one', label: 'One'}, {value: 'two', label: 'Two'}]
  function render(value: string[], emptyPlaceholder?: string) {
    return renderToStaticMarkup(createElement(ChipSelect, {label: '可用模型', options, value, emptyPlaceholder, change() {}}))
  }
  expect(render([], '全部模型')).toContain('placeholder="全部模型"')
  expect(render(['one'], '全部模型')).toContain('placeholder="剩余 1 个"')
  expect(render([])).toContain('placeholder="剩余 2 个"')
})

test('plan ordering skips archived cards and preserves tier identities and the fallback', () => {
  const catalog = create(BillingCatalogSchema, {
    defaultTierId: 'plus',
    plans: [
      {id: 'one', tiers: [{id: 'basic'}, {id: 'plus'}]}, {id: 'old', archived: true},
      {id: 'two'}, {id: 'three'},
    ],
  })
  const moved = movePlan(catalog, 0, 2)
  expect(moved.plans.map(plan => plan.id)).toEqual(['two', 'old', 'three', 'one'])
  expect(moved.defaultTierId).toBe('plus')
  expect(moved.plans[3]).toBe(catalog.plans[0])
  expect(movePlan(moved, 2, 0)).toEqual(catalog)
  expect(movePlan(moved, 1, 1)).toBe(moved)
  expect(movePlan(moved, 2, 3)).toBe(moved)
})

test('changing the fallback targets a single tier and dropping it clears the fallback', () => {
  const catalog = create(BillingCatalogSchema, {
    defaultTierId: 'basic', tiers: [{id: 'basic'}], plans: [{id: 'free', tiers: [{id: 'basic'}]}],
    topups: [{id: 'small', amount: '1'}],
  })
  const plan = create(SubscriptionPlanSchema, {id: 'paid', tiers: [{id: 'pro'}, {id: 'max'}]})
  const next = savePlan(catalog, plan, 'max')
  expect(next.plans).toHaveLength(2)
  expect(next.tiers).toEqual([])
  expect(next.topups).toEqual(catalog.topups)
  expect(next.defaultTierId).toBe('max')
  expect(savePlan(next, catalog.plans[0]).defaultTierId).toBe('max')
  expect(savePlan(next, {...plan, tiers: moveItem(plan.tiers, 1, 0)}).defaultTierId).toBe('max')
  expect(savePlan(next, {...plan, archived: true}).defaultTierId).toBe('')
  const removed = savePlan(next, {...plan, tiers: plan.tiers.slice(0, 1)})
  expect(removed.defaultTierId).toBe('')
  expect(removed.plans[2]).toMatchObject({archived: true, published: false, tiers: [{id: 'max'}]})
  expect(removed.plans[2].id).not.toBe(plan.id)
  expect(removed.plans[1].tiers[0].id).toBe('pro')
  expect(savePlan(next, plan, '').defaultTierId).toBe('')
  expect(catalog.defaultTierId).toBe('basic')
})

test('duplicating a tier keeps independent rights, benefits and quota windows', () => {
  const tier = newTier()
  expect(tier).toMatchObject({balanceOnly: true, rights: {storageDisabled: true, personalAgent: false}})
  const [source] = create(SubscriptionPlanSchema, {tiers: [{
    id: 'original', price: '9.99', label: 'small', rights: {modelIds: ['first']},
    benefits: [{icon: 'bot', text: 'Agent'}], windows: [{id: 'week', amount: '50', period: '168h'}],
  }]}).tiers
  const copy = newTier(source)
  expect(copy.id).not.toBe(source.id)
  expect(copy.windows[0].id).not.toBe(source.windows[0].id)
  expect(copy.price).toBe(source.price)
  copy.rights!.modelIds.push('second')
  copy.windows[0].amount = '100'
  copy.benefits[0].text = 'New'
  expect(source.rights?.modelIds).toEqual(['first'])
  expect(source.windows[0].amount).toBe('50')
  expect(source.benefits[0].text).toBe('Agent')
})

test('a plan saves exact per-tier measurements without granting rights from display text', () => {
  const plan = create(SubscriptionPlanSchema, {
    name: ' Plus ', term: 'monthly', notes: [{text: ' 条款 ', linkText: '详情', url: 'https://example.org'}],
    tiers: [
      {id: 'low', label: ' Lite ', benefits: [{icon: 'bot', text: ' Agent '}], balanceOnly: true, rights: {storageDisabled: true}},
      {id: 'high', label: 'Pro', price: '9007199254740993.50', windows: [{id: 'week', name: '每周', amount: '0.00000000000001'}],
        rights: {storageBytes: 1n, personalAgent: true}},
      {id: 'full', label: 'Max', unlimited: true, rights: {storageDisabled: false}},
    ],
  })
  const form = new FormData()
  form.set(tierField('high'), '1.5')
  form.set(tierField('high') + 'Unit', 'G')
  form.set(tierField('high', 'week'), '7')
  form.set(tierField('high', 'week') + 'Unit', 'd')
  const saved = planInput(plan, form)
  expect(saved).toMatchObject({
    name: 'Plus', term: 'monthly', notes: [{text: '条款', linkText: '详情', url: 'https://example.org'}],
    tiers: [
      {label: 'Lite', price: '', benefits: [{icon: 'bot', text: 'Agent'}], rights: {personalAgent: false, storageDisabled: true}},
      {label: 'Pro', price: '9007199254740993.50', windows: [{period: '604800000000000ns', amount: '0.00000000000001'}],
        rights: {storageBytes: 1610612736n, personalAgent: true}},
      {label: 'Max', unlimited: true, rights: {storageDisabled: false, storageBytes: 0n}},
    ],
  })
  expect(plan.tiers[1].rights?.storageBytes).toBe(1n)
})

test('only multi-tier plans need distinct labels and paid tiers need a positive price', () => {
  const plan = create(SubscriptionPlanSchema, {name: 'Basic', term: 'unlimited', tiers: [newTier()]})
  const form = new FormData()
  expect(planInput(plan, form).tiers[0].label).toBe('')
  plan.tiers.push(newTier())
  expect(() => planInput(plan, form)).toThrow('名称')
  plan.tiers[0].label = 'Lite'
  plan.tiers[1].label = ' Lite '
  expect(() => planInput(plan, form)).toThrow('重复')
  plan.tiers[1].label = 'Pro'
  plan.tiers[1].price = '0.00'
  expect(() => planInput(plan, form)).toThrow('售价')
  plan.tiers[1].price = ''
  const invalid = create(SubscriptionPlanSchema, {name: plan.name, tiers: plan.tiers, notes: [{linkText: '说明', url: 'ftp://example.org'}]})
  expect(() => planInput(invalid, form)).toThrow('链接地址')
})
