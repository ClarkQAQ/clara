import { create } from '@bufbuild/protobuf'
import { expect, test } from 'bun:test'
import { createModelPriceDraft, createTimeRangeDraft, modelPriceInput } from './src/admin-model-pricing-values'
import { billingDurationSetting, billingSettingsInput } from './src/admin-settings-values'
import { billingAmountLabel, billingBalanceLabel, subscriptionEndLabel } from './src/billing-display'
import { ModelPriceSchema } from './src/rpc/cloud/v1/models_pb'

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

test('subscription tiers preserve stable IDs, reset periods, and amount precision', () => {
  const form = new FormData()
  form.append('billingTier', 'pro')
  form.set('tier:pro:name', '\u4E13\u4E1A\u7248')
  form.set('tier:pro:duration', '30')
  form.set('tier:pro:durationUnit', 'd')
  form.append('tier:pro:window', 'short')
  form.set('tier:pro:window:short:name', '\u77ED\u5468\u671F')
  form.set('tier:pro:window:short:period', '5')
  form.set('tier:pro:window:short:periodUnit', 'h')
  form.set('tier:pro:window:short:amount', '0.00000000000001')
  form.append('tier:pro:window', 'weekly')
  form.set('tier:pro:window:weekly:name', '\u6BCF\u5468')
  form.set('tier:pro:window:weekly:period', '7')
  form.set('tier:pro:window:weekly:periodUnit', 'd')
  form.set('tier:pro:window:weekly:amount', '9007199254740993.50')

  expect(billingSettingsInput(form, 'USD')).toEqual({
    currency: 'USD',
    defaultTierId: '',
    tiers: [{
      id: 'pro', name: '\u4E13\u4E1A\u7248', defaultDuration: '2592000000000000ns', unlimited: false,
      windows: [
        {id: 'short', name: '\u77ED\u5468\u671F', period: '18000000000000ns', amount: '0.00000000000001'},
        {id: 'weekly', name: '\u6BCF\u5468', period: '604800000000000ns', amount: '9007199254740993.50'},
      ],
    }],
  })
})

test('default subscription tier can use an unlimited term with a recurring quota', () => {
  const form = new FormData()
  form.set('defaultTierId', 'standard')
  form.append('billingTier', 'standard')
  form.set('tier:standard:name', '标准版')
  form.set('tier:standard:noExpiration', 'on')
  form.append('tier:standard:window', 'weekly')
  form.set('tier:standard:window:weekly:name', '每周')
  form.set('tier:standard:window:weekly:period', '7')
  form.set('tier:standard:window:weekly:periodUnit', 'd')
  form.set('tier:standard:window:weekly:amount', '10')

  expect(billingSettingsInput(form, 'USD')).toEqual({
    currency: 'USD',
    defaultTierId: 'standard',
    tiers: [{
      id: 'standard', name: '标准版', defaultDuration: 'unlimited', unlimited: false,
      windows: [{id: 'weekly', name: '每周', period: '604800000000000ns', amount: '10'}],
    }],
  })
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
